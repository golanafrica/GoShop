# 🚨 GoShop - Production Runbook & Checklist

Ce document est la référence absolue pour tout déploiement en production ou intervention d'urgence sur la plateforme GoShop.

---

## ✅ 1. Checklist de Pré-Déploiement

- [ ] **Secrets** : Vérifier que le fichier `.env` de production contient des secrets uniques (JWT, Encryption, DB, Webhooks). *Ne jamais réutiliser les secrets de staging/dev.*
- [ ] **Variables d'environnement** : `APP_ENV=production`, `FREEZE_JOB_HARD_DISABLED=false`, `BCRYPT_COST=12`.
- [ ] **Base de données** : Effectuer un snapshot/backup complet de la base PostgreSQL avant toute migration.
- [ ] **Migrations** : Vérifier que toutes les migrations dans `migrations/` sont réversibles ou "safe" (pas de `DROP COLUMN` sans période de grâce).
- [ ] **CI/CD** : S'assurer que la branche `main` est verte (tous les checks GitHub Actions : tests, gosec, govulncheck, trivy).

---

## 🚀 2. Procédure de Déploiement

1. Merge de la Pull Request validée vers `main`.
2. Le pipeline CI/CD build et push l'image Docker vers GHCR.
3. Sur le serveur de production :
   ```bash
   docker compose pull
   docker compose up -d --no-deps goshop