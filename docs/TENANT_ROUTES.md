# Tenant routing

- Shop-scoped API: TenantResolver + RequireShopAccess (X-Shop-Slug only outside production)
- /api/shops CRUD: auth + owner check in usecase
- /api/admin/*: RequireRoles only
- Public: API key / invitation tokens
## Merchant financial authorization

Tenant resolution alone is not authorization. All shop-scoped access requires ownership or an active, non-deleted collaborator in the authenticated user's shop. Financial permission checks use the stored explicit flags, including for `shop_admin` collaborators (role defaults grant the usual flags).

| Operation | Required collaborator permission |
|---|---|
| Wallet, payment and withdrawal reads; COD financial reads | `can_view_payments` |
| Initiate withdrawal | `can_withdraw` (KYC and wallet rules still apply) |
| Payment initiation/completion/sync, order delivery/cancellation, delivery and COD proofs, voucher redemption, installment order creation | `can_manage_orders` |
| Merchant statement, export, overview, installment dashboard | `can_view_reports` |
| Configure installment plan | `can_manage_products` |
| Payment refund, manual COD collection/retry, manual installment escrow release | Shop owner only (no dedicated collaborator permission exists yet) |

Owners can access all of these routes. Access denials return 403; missing authentication returns 401; authorization-store errors return 503 and never permit financial execution. These route guards do not replace resource-level ownership, verified provider evidence, or transaction invariants; those are addressed separately in the audit remediation.
