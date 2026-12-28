package producthandler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	dto "Goshop/application/dto/product_dto"
	"Goshop/application/metrics"
	productuscase "Goshop/application/usecase/product_uscase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

type ProductHandler struct {
	createProductUsecase  *productuscase.CreateProductUsecase
	listProductUsecase    *productuscase.ListProductUsecase
	getProductByIdUsecase *productuscase.GetProductByIdUsecase
	updateProductUsecase  *productuscase.UpdateProductUsecase
	deleteProductUsecase  *productuscase.DeleteProductUsecase
}

func NewProductHandler(
	repo repository.ProductRepository,
	txManager repository.TxManager,
) *ProductHandler {
	createProductUC := productuscase.NewCreateProductUsecase(repo, txManager)
	updateProductUC := productuscase.NewUpdateProductUsecase(repo, txManager)
	deleteProductUC := productuscase.NewDeleteProductUsecase(repo, txManager)
	if uow, ok := txManager.(repository.UnitOfWork); ok {
		createProductUC.WithUnitOfWork(uow)
		updateProductUC.WithUnitOfWork(uow)
		deleteProductUC.WithUnitOfWork(uow)
	}
	return &ProductHandler{
		createProductUsecase:  createProductUC,
		listProductUsecase:    productuscase.NewListProductUsecase(repo, txManager),
		getProductByIdUsecase: productuscase.NewGetProductByIdUsecase(repo, txManager),
		updateProductUsecase:  updateProductUC,
		deleteProductUsecase:  deleteProductUC,
	}
}

// @Summary Créer un nouveau produit
// @Description Crée un nouveau produit dans le catalogue de la boutique active.
// @Tags Products
// @Accept json
// @Produce json
// @Param request body dto.CreateProductRequest true "Détails du produit à créer"
// @Success 201 {object} dto.ProductResponse
// @Failure 400 {object} utils.AppError "Payload invalide ou validation échouée"
// @Failure 401 {object} utils.AppError "Non autorisé"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/products [post]
func (ph *ProductHandler) CreateProduct(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	logger.Info().Str("method", r.Method).Str("path", r.URL.Path).Msg("Creating product")

	var req dto.CreateProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload")
		return utils.ErrInvalidPayload
	}

	if err := req.Validate(); err != nil {
		logger.Warn().Err(err).Msg("Validation failed")
		return utils.ErrValidationFailed
	}

	product, err := ph.createProductUsecase.Execute(ctx, req)
	duration := time.Since(start).Seconds()

	if err != nil {
		// 📊 MÉTRIQUES : Échec création
		metrics.ProductsOperationDuration.WithLabelValues("create").Observe(duration)
		metrics.ProductsOperationErrors.WithLabelValues("create", "business_error").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("product_create", "product_handler").Inc()

		logger.Error().Err(err).Str("product_name", req.Name).
			Float64("duration_seconds", duration).
			Msg("Failed to create product")

		var appErr *utils.AppError
		if errors.As(err, &appErr) {
			return appErr
		}
		return utils.ErrProductCreateFail
	}

	// 📊 MÉTRIQUES : Succès création
	metrics.ProductsCreatedTotal.Inc()
	metrics.ProductsCreateDuration.Observe(duration)
	metrics.ProductsOperationDuration.WithLabelValues("create").Observe(duration)

	logger.Info().
		Str("product_id", product.ID).
		Str("product_name", product.Name).
		Int64("price_cents", product.PriceCents).
		Int("stock", product.Stock).
		Float64("duration_seconds", duration).
		Msg("Product created successfully")

	utils.WriteJSON(w, http.StatusCreated, product)
	return nil
}

// @Summary Lister les produits de la boutique
// @Description Retourne la liste paginée et filtrée des produits de la boutique active (supporte la recherche Full Text Search).
// @Tags Products
// @Accept json
// @Produce json
// @Param search query string false "Terme de recherche"
// @Param limit query int false "Nombre de résultats (défaut: 50, max: 100)"
// @Param offset query int false "Décalage (défaut: 0)"
// @Param min_price query int false "Prix minimum en centimes"
// @Param max_price query int false "Prix maximum en centimes"
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} utils.AppError "Non autorisé"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/products [get]
func (ph *ProductHandler) GetAllProducts(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	logger.Info().Str("method", r.Method).Str("path", r.URL.Path).Str("query", r.URL.RawQuery).Msg("Listing products with filters")

	req := &dto.ListProductsRequest{
		Search: r.URL.Query().Get("search"),
		Limit:  50,
		Offset: 0,
	}

	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 100 {
			req.Limit = l
		}
	}

	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			req.Offset = o
		}
	}

	if minStr := r.URL.Query().Get("min_price"); minStr != "" {
		if val, err := strconv.ParseInt(minStr, 10, 64); err == nil {
			req.MinPriceCents = val
		}
	}

	if maxStr := r.URL.Query().Get("max_price"); maxStr != "" {
		if val, err := strconv.ParseInt(maxStr, 10, 64); err == nil {
			req.MaxPriceCents = val
		}
	}

	logger.Debug().
		Str("search", req.Search).
		Int64("min_price", req.MinPriceCents).
		Int64("max_price", req.MaxPriceCents).
		Int("limit", req.Limit).
		Int("offset", req.Offset).
		Msg("Filter parameters parsed")

	products, err := ph.listProductUsecase.Execute(ctx, req)
	duration := time.Since(start).Seconds()

	if err != nil {
		// 📊 MÉTRIQUES : Échec listing
		metrics.ProductsOperationDuration.WithLabelValues("list").Observe(duration)
		metrics.ProductsOperationErrors.WithLabelValues("list", "query_error").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("product_list", "product_handler").Inc()

		logger.Error().Err(err).
			Float64("duration_seconds", duration).
			Msg("Failed to list products")

		var appErr *utils.AppError
		if errors.As(err, &appErr) {
			return appErr
		}
		return utils.ErrInternalServer
	}

	// 📊 MÉTRIQUES : Succès listing
	metrics.ProductsListDuration.Observe(duration)
	metrics.ProductsOperationDuration.WithLabelValues("list").Observe(duration)
	metrics.ProductsListedCount.Observe(float64(len(products)))

	logger.Info().
		Int("count", len(products)).
		Int("limit", req.Limit).
		Int("offset", req.Offset).
		Float64("duration_seconds", duration).
		Msg("Products listed successfully")

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"count":   len(products),
		"data":    products,
	})
	return nil
}

// @Summary Récupérer un produit par son ID
// @Description Retourne les détails complets d'un produit spécifique de la boutique active.
// @Tags Products
// @Accept json
// @Produce json
// @Param id path string true "ID du produit (UUID)"
// @Success 200 {object} dto.ProductResponse
// @Failure 400 {object} utils.AppError "ID de produit manquant"
// @Failure 401 {object} utils.AppError "Non autorisé"
// @Failure 404 {object} utils.AppError "Produit introuvable"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/products/{id} [get]
func (ph *ProductHandler) GetProductById(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	id := chi.URLParam(r, "id")
	logger := zerolog.Ctx(ctx)

	logger.Info().Str("product_id", id).Msg("Getting product by ID")

	product, err := ph.getProductByIdUsecase.Execute(ctx, id)
	duration := time.Since(start).Seconds()

	if err != nil {
		// 📊 MÉTRIQUES : Échec
		metrics.ProductsOperationDuration.WithLabelValues("get").Observe(duration)

		var appErr *utils.AppError
		if errors.As(err, &appErr) && appErr.Code == "PRODUCT_NOT_FOUND" {
			// 404 n'est pas une erreur applicative, juste un not found
			metrics.ProductsOperationErrors.WithLabelValues("get", "not_found").Inc()
			logger.Warn().Err(err).
				Str("product_id", id).
				Float64("duration_seconds", duration).
				Msg("Product not found")
			return utils.ErrProductNotFound
		}

		// Vraie erreur applicative
		metrics.ProductsOperationErrors.WithLabelValues("get", "business_error").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("product_get", "product_handler").Inc()

		logger.Error().Err(err).
			Str("product_id", id).
			Float64("duration_seconds", duration).
			Msg("Failed to get product")

		if errors.As(err, &appErr) {
			return appErr
		}
		return utils.ErrInternalServer
	}

	// 📊 MÉTRIQUES : Succès
	metrics.ProductsGetDuration.Observe(duration)
	metrics.ProductsOperationDuration.WithLabelValues("get").Observe(duration)

	logger.Info().
		Str("product_id", product.ID).
		Str("product_name", product.Name).
		Int64("price_cents", product.PriceCents).
		Float64("duration_seconds", duration).
		Msg("Product retrieved successfully")

	utils.WriteJSON(w, http.StatusOK, product)
	return nil
}

// @Summary Mettre à jour un produit
// @Description Met à jour les informations d'un produit existant dans la boutique active.
// @Tags Products
// @Accept json
// @Produce json
// @Param id path string true "ID du produit (UUID)"
// @Param request body dto.UpdateProductRequest true "Nouvelles données du produit"
// @Success 200 {object} dto.ProductResponse
// @Failure 400 {object} utils.AppError "Payload invalide ou ID manquant"
// @Failure 401 {object} utils.AppError "Non autorisé"
// @Failure 404 {object} utils.AppError "Produit introuvable"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/products/{id} [put]
func (ph *ProductHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	id := chi.URLParam(r, "id")
	logger := zerolog.Ctx(ctx)

	logger.Info().Str("product_id", id).Msg("Updating product")

	var req dto.UpdateProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload for update")
		return utils.ErrInvalidPayload
	}

	if err := req.Validate(); err != nil {
		logger.Warn().Err(err).Msg("Update validation failed")
		return utils.ErrValidationFailed
	}

	product := &entity.Product{
		ID:          id,
		Name:        req.Name,
		Description: req.Description,
		PriceCents:  req.PriceCents,
		Stock:       req.Stock,
	}

	updated, err := ph.updateProductUsecase.Execute(ctx, product)
	duration := time.Since(start).Seconds()

	if err != nil {
		// 📊 MÉTRIQUES : Échec update
		metrics.ProductsOperationDuration.WithLabelValues("update").Observe(duration)

		var appErr *utils.AppError
		if errors.As(err, &appErr) && appErr.Code == "PRODUCT_NOT_FOUND" {
			metrics.ProductsOperationErrors.WithLabelValues("update", "not_found").Inc()
			logger.Warn().Err(err).
				Str("product_id", id).
				Float64("duration_seconds", duration).
				Msg("Product not found for update")
			return utils.ErrProductNotFound
		}

		metrics.ProductsOperationErrors.WithLabelValues("update", "business_error").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("product_update", "product_handler").Inc()

		logger.Error().Err(err).
			Str("product_id", id).
			Str("product_name", req.Name).
			Float64("duration_seconds", duration).
			Msg("Failed to update product")

		if errors.As(err, &appErr) {
			return appErr
		}
		return utils.ErrProductUpdateFail
	}

	// 📊 MÉTRIQUES : Succès update
	metrics.ProductsUpdatedTotal.Inc()
	metrics.ProductsOperationDuration.WithLabelValues("update").Observe(duration)

	response := dto.ProductResponse{
		ID:          updated.ID,
		Name:        updated.Name,
		Description: updated.Description,
		PriceCents:  updated.PriceCents,
		Stock:       updated.Stock,
		CreatedAt:   updated.CreatedAt.Format("2006-01-02 15:04:05"),
		UpdatedAt:   updated.UpdatedAt.Format("2006-01-02 15:04:05"),
	}

	logger.Info().
		Str("product_id", response.ID).
		Str("product_name", response.Name).
		Int64("price_cents", response.PriceCents).
		Float64("duration_seconds", duration).
		Msg("Product updated successfully")

	utils.WriteJSON(w, http.StatusOK, response)
	return nil
}

// @Summary Supprimer un produit
// @Description Supprime (soft delete) un produit du catalogue de la boutique active.
// @Tags Products
// @Accept json
// @Produce json
// @Param id path string true "ID du produit (UUID)"
// @Success 204 "Produit supprimé avec succès"
// @Failure 400 {object} utils.AppError "ID de produit manquant"
// @Failure 401 {object} utils.AppError "Non autorisé"
// @Failure 404 {object} utils.AppError "Produit introuvable"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/products/{id} [delete]
func (ph *ProductHandler) DeleteProduct(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	id := chi.URLParam(r, "id")
	logger := zerolog.Ctx(ctx)

	logger.Info().Str("product_id", id).Msg("Deleting product")

	if err := ph.deleteProductUsecase.Execute(ctx, id); err != nil {
		duration := time.Since(start).Seconds()

		// 📊 MÉTRIQUES : Échec deletion
		metrics.ProductsOperationDuration.WithLabelValues("delete").Observe(duration)

		var appErr *utils.AppError
		if errors.As(err, &appErr) {
			switch appErr.Code {
			case "PRODUCT_NOT_FOUND":
				metrics.ProductsOperationErrors.WithLabelValues("delete", "not_found").Inc()
				logger.Warn().Err(err).
					Str("product_id", id).
					Float64("duration_seconds", duration).
					Msg("Product not found for deletion")
				return utils.ErrProductNotFound
			case "PRODUCT_DELETE_FAILED":
				metrics.ProductsOperationErrors.WithLabelValues("delete", "business_error").Inc()
				metrics.ApplicationErrorsTotal.WithLabelValues("product_delete", "product_handler").Inc()
				logger.Error().Err(err).
					Str("product_id", id).
					Float64("duration_seconds", duration).
					Msg("Failed to delete product")
				return utils.ErrProductDeleteFail
			default:
				metrics.ProductsOperationErrors.WithLabelValues("delete", "unknown").Inc()
				return appErr
			}
		}

		metrics.ProductsOperationErrors.WithLabelValues("delete", "unknown").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("product_delete", "product_handler").Inc()
		logger.Error().Err(err).
			Str("product_id", id).
			Float64("duration_seconds", duration).
			Msg("Failed to delete product")
		return utils.ErrProductDeleteFail
	}

	// 📊 MÉTRIQUES : Succès deletion
	duration := time.Since(start).Seconds()
	metrics.ProductsDeletedTotal.Inc()
	metrics.ProductsOperationDuration.WithLabelValues("delete").Observe(duration)

	logger.Info().
		Str("product_id", id).
		Float64("duration_seconds", duration).
		Msg("Product deleted successfully")

	w.WriteHeader(http.StatusNoContent)
	return nil
}
