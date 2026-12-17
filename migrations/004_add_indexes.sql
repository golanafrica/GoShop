-- migrations/004_add_indexes.sql
-- ============================================
-- PHASE 2 : Optimisation des performances
-- ============================================
-- 🆕 FIX : Protect index creation against concurrent migration runs (prevents deadlocks in CI)

DO $$
BEGIN
    -- Index sur email pour accélérer les recherches d'utilisateurs
    IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_users_email') THEN
        CREATE INDEX idx_users_email ON users(email);
    END IF;

    -- Index fonctionnel pour recherches case-insensitive
    IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_users_email_lower') THEN
        CREATE INDEX idx_users_email_lower ON users(LOWER(email));
    END IF;

    -- Index sur les timestamps pour les tris et filtres
    IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_payments_created_at') THEN
        CREATE INDEX idx_payments_created_at ON payments(created_at DESC);
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_orders_created_at') THEN
        CREATE INDEX idx_orders_created_at ON orders(created_at DESC);
    END IF;
END $$;