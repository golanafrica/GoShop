# PR178: payout preflight gate (no dispatch)

The public YengaPay contract supplied to the project documents payout POST,
its response and final webhooks. It does not establish a read-only guaranteed
fee ceiling, exclusive liquidity reservation, or POST idempotency semantics.
Do NOT use a payout POST to obtain a fee quote; do not treat a tariff estimate,
a dashboard screenshot, a balance read, or an admin assertion as a provider
guarantee. The normalized provider guarantee interface is a required future
capability, not a claim that YengaPay offers these endpoints or fields. There
is deliberately no real adapter, config, HTTP mutation or worker for it.

Migration 087 derives a read-only current local preflight context from the
protected funding and the durable pay-in evidence (#177). A local readiness
report distinguishes missing/stale payment evidence from missing or invalid
funding. The current owner GET exposes this diagnostic without any provider
network call, recipient, token, guarantee ID or transfer authorization.

For a future verified provider contract, the strictly internal assessment
requires a provider-enforced maximum fee not exceeding the reserved ceiling
(explicit zero is distinct from absent), and a provider-side exclusive
reservation covering the entire customer principal plus guaranteed fees. Both
must be bound to the exact environment, organization, project, method,
currency, reference, recipient and principal, with explicit provider-issued
guarantee identifiers and validity timestamps. A balance observation alone
does not prevent two concurrent payouts consuming the same liquidity.

The local snapshot includes the full refund and immutable payout identity,
current active reservation and fresh (<2 minutes) durable original pay-in
observation. It is reloaded after any future trusted reader call. Missing,
stale, changed, frozen, cancelled or ambiguous evidence fails closed.
A successful simulated assessment has dispatch_allowed=false, just like all
other results. No new provider guarantee is stored or consumed here; the
assessment does not grant authority and must never be used as a dispatch
claim. Future code needs verified provider contract, durable one-time
consumption of the external guarantee IDs and a crash-safe local claim,
strict revalidation and safe reconciliation after ambiguous network outcomes.

No real provider keys or transfers are exercised. Production payout remains
blocked until these external prerequisites and settlement are established.

## Follow-up

The internal sandbox-only one-shot fence is described in [refund-payout-dispatch-fence.md](refund-payout-dispatch-fence.md). No live payout integration is enabled.

## PR185 : indications de tarifs et de solde

Voir [diagnostic YengaPay en lecture seule](refund-yengapay-indicative-funding-2026-12-18.md). Les endpoints documentés de configuration et statistiques sont distincts de la garantie exigée par cette PR ; leur lecture ne peut pas autoriser un envoi.
