// cmd/api/main.go
package main

// @title GoShop API
// @version 1.0.0
// @description GoShop - E-commerce API with observability and metrics
// @termsOfService http://swagger.io/terms/
// @contact.name API Support
// @contact.email support@goshop.dev
// @license.name Apache-2.0
// @license.url https://opensource.org/licenses/MIT
// @host localhost:8080
// @BasePath /
// @schemes http
// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name Authorization

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"Goshop/config"
	"Goshop/config/setupLogging"
	"Goshop/infrastructure/postgres"
	"Goshop/interfaces/utils"
	"Goshop/internal/app"

	_ "Goshop/docs"

	_ "github.com/lib/pq"
)

func main() {
	// 1. Charger la config de logging
	loggingConfig := setupLogging.GetDefaultConfig()
	appLogger := setupLogging.NewLogger(loggingConfig)

	appLogger.Info().Msg("🚀 Démarrage de GoShop API")

	// 2. Charger la configuration applicative (DB, port, etc.)
	cfg := config.LoadConfig()

	// 🚨 SÉCURITÉ CRITIQUE : Validation stricte du secret JWT
	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" || len(jwtSecret) < 32 {
		appLogger.Fatal().Msg("🚨 ERREUR FATALE DE SÉCURITÉ : JWT_SECRET est manquant ou trop court (< 32 caractères). Veuillez le définir dans votre fichier .env. Arrêt du serveur.")
	}

	// Initialisation sécurisée du package JWT
	utils.InitJWT(jwtSecret)
	appLogger.Info().Msg("✅ Secret JWT initialisé et validé avec succès")

	// Log de la configuration (version safe, sans mot de passe)
	appLogger.Info().
		Int("app_port", cfg.AppPort).
		Str("db_host", cfg.DBHost).
		Int("db_port", cfg.DBPort).
		Str("db_user", cfg.DBUser).
		Str("db_name", cfg.DBName).
		Bool("has_db_password", cfg.DBPassword != "").
		Msg("Configuration chargée")

	// 3. Connexion à la base de données
	appLogger.Info().Msg("Connexion à la base de données...")
	db, err := postgres.Connect(cfg.GetDBConnString())
	if err != nil {
		appLogger.Fatal().
			Err(err).
			Str("db_host", cfg.DBHost).
			Str("db_name", cfg.DBName).
			Str("db_user", cfg.DBUser).
			Msg("Échec de connexion à la base de données")
	}

	// Production must use non-owner credentials with the PR193 privilege
	// boundary. Fail before starting HTTP routes, schedulers or workers.
	env:=strings.ToLower(strings.TrimSpace(cfg.Environment))
	if env=="production" || env=="prod" {
		checkCtx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
		err:=postgres.ValidateRefundRuntimePrivileges(checkCtx,db)
		cancel()
		if err!=nil {
			_ = db.Close()
			appLogger.Fatal().Msg("Unsafe PostgreSQL runtime privileges; apply the PR193 role provisioning and use the restricted API login")
		}
	}

	// ── 🆕 Warm-up : évite le cold start au premier login ──
	warmupCtx, warmupCancel := context.WithTimeout(context.Background(), 5*time.Second)

	// Utilisation de PingContext pour respecter le timeout
	if err := db.PingContext(warmupCtx); err != nil {
		warmupCancel()
		appLogger.Fatal().Err(err).Msg("Échec ping initial PostgreSQL")
	}

	// Pré-ouvre 2 connexions physiques pour que la 1ère requête métier soit instantanée
	// (Adapté pour database/sql standard au lieu de pgx.Acquire)
	for i := 0; i < 2; i++ {
		conn, err := db.Conn(warmupCtx)
		if err != nil {
			warmupCancel()
			appLogger.Fatal().Err(err).Int("connexion", i+1).Msg("Échec warm-up pool")
		}
		_ = conn.Close() // ✅ PR-8 FIX : Best-effort close, le pool gère la connexion physique
	}
	warmupCancel()
	appLogger.Info().Msg("✅ Pool PostgreSQL warm-up terminé (Cold start éliminé)")
	// ── Fin warm-up ──

	appLogger.Info().Msg("✅ Connexion à la base de données établie")

	// 🆕 v4.4.21 : Initialisation de Redis (pour rate limiting + cache)
	appLogger.Info().Msg("Connexion à Redis...")
	if err := utils.InitRedis(); err != nil {
		appLogger.Warn().
			Err(err).
			Msg("⚠️ Redis non disponible - fallback sur mémoire pour le rate limiting")
	} else {
		appLogger.Info().Msg("✅ Connexion à Redis établie")
	}

	// 4. Créer l'application avec logging
	appLogger.Info().Msg("Initialisation de l'application...")
	appInstance := app.NewApp(db, appLogger)

	// 5. Configurer le serveur
	server := &http.Server{
		Addr:         ":" + strconv.Itoa(cfg.AppPort),
		Handler:      appInstance.Handler(),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// 6. Démarrer le serveur dans une goroutine
	go func() {
		appLogger.Info().
			Str("address", server.Addr).
			Str("environment", loggingConfig.Environment).
			Str("log_level", loggingConfig.LogLevel).
			Str("service_name", loggingConfig.ServiceName).
			Str("version", loggingConfig.Version).
			Msg("🚀 Serveur HTTP démarré")

		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			appLogger.Fatal().Err(err).Msg("❌ Erreur critique du serveur")
		}
	}()

	// 7. Graceful shutdown complet
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	appLogger.Info().Msg("👋 Arrêt gracieux du serveur demandé...")

	// Shutdown HTTP propre
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		appLogger.Fatal().Err(err).Msg("💀 Forcé à arrêter immédiatement")
	}

	// Fermer les dépendances dans l'ordre inverse
	appLogger.Info().Msg("Fermeture des connexions...")
	_ = db.Close() // ✅ PR-8 FIX : Best-effort close
	if utils.Rdb != nil {
		_ = utils.Rdb.Close() // ✅ PR-8 FIX : Best-effort close
	}

	appLogger.Info().Msg("✅ Serveur arrêté proprement")
}
