# Orange Money Burkina Faso — direct provider preparation (PR #199)

## Public-source findings (2026-12-19)

- [Orange Connect Burkina Faso](https://connect.orange.bf/) advertises online collection and cash-in products. Product descriptions and advertised indicative prices do not establish a refund contract.
- [Orange Business — online payment](https://www.orange.bf/business/fr/orange-money-paiement-en-ligne.html) describes the country-specific merchant onboarding, confidentiality agreement, test integration, contract and settlement schedule.
- [Orange Business — grouped payments](https://www.orange.bf/business/fr/orange-money-paiement-groupe.html) describes multi-beneficiary disbursement as a separate contracted product. It does not establish an API for refunds linked to an original pay-in.
- [Orange Developer — Web Payment FAQ](https://developer.orange.com/apis/om-webpay/faq) describes merchant status and local operator onboarding.

The reviewed public material does not qualify a Burkina Faso refund wire protocol: no verified refund URL/schema, credentials, status/finality semantics, cost and liquidity guarantee, beneficiary identity, original pay-in linkage, authoritative treasury proof, idempotency or timeout recovery. Do not assume the generic Web Payment API is the local BF product; do not assume cash-in or grouped payment is an authorized refund. No real Orange account or private contract has been tested.

## Runtime isolation

The ordinary provider code `orange_money` remains historical: it has been used by the dev/test mock; it is not proof of a direct Orange financial transaction. The disabled `OrangeMoneyBFDirectProvider` deliberately has no transport or credentials and returns errors for every operation including legacy Refund, which has made no submission. It is not registered by the application.

| APP_ENV | ORANGE_MONEY_MODE | Orange selection | Moov mock |
| --- | --- | --- | --- |
| development / dev / test | unset or mock | existing simulator only | enabled |
| development / dev / test | disabled | unavailable | enabled |
| production / prod / staging / sandbox / unknown / missing | unset or disabled | unavailable | disabled |
| outside explicit dev/test | mock | startup refused | not enabled |
| any | direct | startup refused: contract not qualified | not enabled |
| any | invalid | startup refused | not enabled |

Mode and environment are trimmed and case-normalized. Explicit direct selection must fail rather than falling back to the mock or Yenga. Ordinary Yenga registration and its Orange operator channel remain unchanged. The existing mock is never trusted as refund proof. Application mock registration is invoked only after selection policy succeeds. Existing local setups relying on implicit mocks must set APP_ENV=development or test explicitly; staging integration against real PSPs must not use mocks. Never set a development environment against a production DB.

Availability is checked before creating a local payment row; actual initiation is still after durable creation. A disabled provider therefore does not leave a ghost PENDING payment, while an uncertain real initiation retains prior recovery behavior.

## Qualification checklist (future implementation)

* Signed country/product-specific contract and permitted operation types (pay-in, refund linked to original, disbursement if explicitly permitted), sandbox and production credentials separated, authenticated status and callback contract.
* Distinct immutable provider, account/merchant, environment, currency, original provider reference and refund identity; distinguish every historical mock row and Yenga operator event. No automatic reinterpretation of old rows, and no migration copying speculative provider scope.
* Verify full original amount, exact recipient, original transaction and fees independently. Only accept known authoritative states. Verify refund finality including failures, timeouts and late contradictions.
* Enforce stable provider idempotency and committed uncertainty fencing; no retry/cross-PSP fallback unless authoritative evidence and the future settlement contract permit it.
* Independent fee ceiling and availability proof, merchant coverage, treasury movement and statement proof, exact customer credit. The merchant at fault covers fees, customer receives full principal, GoShop commission preserved; disputed/no-fault cases remain manual.
* Add forward schema migrations and integrity/privilege tests **only when** real contract identifies the necessary fields. The current Yenga-specific 082–094 identity and evidence must never store direct Orange evidence. Test and qualify on real Orange sandbox before any production switch or settlement activation.

## Validation

Tests exercise the effective application registry composition, including production alias, missing and unknown environment, disabled and invalid mode, direct request refused in every environment, and existing Yenga registration retained. The disabled provider cannot initiate, report status, validate a webhook, send a refund or acquire legacy Yenga evidence. Payment initiation tests forbid a local write or escrow action when the provider is unavailable. PostgreSQL integration demonstrates that a direct Orange provider label with Yenga-looking metadata/references cannot create a Yenga refund identity or ledger movement.

No SQL migration or script, no live PSP request, callback contract, payment dispatch or settlement activation in this PR.
