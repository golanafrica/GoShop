# Refund evidence routing (read-only)

The existing financial persistence and evidence protocol (migrations 082–094) is YengaPay-specific. The registry in infrastructure/payment is deliberately separate from the ordinary payment provider registry. It does not call Provider.Refund, InitiatePayment, cash-out, payout creation or a retry.

## Exact route

A route combines PSP, evidence protocol version, environment, organization, payout project, payment method and currency. The binding contains the explicitly configured original pay-in project as well. An unknown route, duplicate, typed-nil reader, unsupported protocol or absent capability is rejected. No default provider, project, environment or operator is selected. ORANGE_MONEY is an operator on a YengaPay route; it is not the direct Orange Money PSP. The current bridge is explicitly for the persisted Yenga v1 expectations, not a generic Orange Money API contract. Readers are injected by trusted server-side composition only, not by request parameters.

## Available capabilities

| Evidence | Concrete Yenga adapter wired by the binding factory | Other PSPs |
|---|---|---|
| Original pay-in | Strict authenticated read, exact original project | Not qualified |
| Indicative funding | Optional strict sandbox payout config/stats read, not a fee or funding guarantee | Not qualified |
| Payout outcome | Unavailable | Not qualified |
| Provider guarantees | Unavailable | Not qualified |
| Treasury movement | Unavailable | Not qualified |
| Treasury statement | Unavailable | Not qualified |
| Dispatch / settlement / retry | Never granted by this registry | Never granted |

The generic binding has independent slots so existing use cases can consume explicit, qualified readers when available. Integration-test fixtures are not production qualifications. All payout evidence slots are sandbox-only. Existing strict pay-in reading retains its own environment checks. The factory only binds the already-existing pay-in and indicative funding readers. The registry does not weaken existing evidence validation, committed uncertainty fences, transactions or financial guards. No API, worker, or payout orchestration is enabled by this change.

## Next provider

Before direct Orange Money can be enabled, establish its official country-specific contract and test credentials, distinct provider identity and protocol, original payment/refund linkage, beneficiary and fee guarantees, outcome mapping, treasury proof and stable idempotency/uncertainty recovery. Add provider-aware durable identity and forward migrations as required. Never reinterpret YengaPay references (YP/YPPO), scopes or evidence as Orange Money evidence. Until then, fail closed rather than routing via YengaPay or legacy cash-out.

Tests exercise exact route isolation, absent capabilities, wrong original project, independent HTTP read adapters via local fixtures, and the existing database-backed pay-in, payout outcome and shadow journal flows using the bridge. No real payment or payout is attempted. Existing migrations remain unmodified.

See [Orange Money Burkina Faso preparation](refund-orange-money-bf-preparation.md) for the explicit disabled direct boundary, mock isolation and qualification checklist.
