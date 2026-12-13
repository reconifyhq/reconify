---
title: Journal validation
description: Per-currency double-entry validation for caller-supplied journals.
---

# Journal validation

`engine/journal` validates an application's own double-entry journal before
the application maps journal evidence to `domain.Transaction` values and
reconciles them against provider records. It is a library package: no CLI
command or config key uses it yet.

```go
report := journal.Validate(entries, lines)
for _, result := range report.Results {
    // result.EntryID, result.Status, result.Totals, result.Reasons
}
// report.Reasons: findings with no present entry ID to attach to.
```

## Scope

- Account IDs are opaque. There is no chart of accounts, account purpose,
  tenant, provider mapping, or UI policy.
- Reversal and replacement links are evidence supplied by the caller, not a
  correction workflow.
- Matching journal lines to provider records is out of scope. Callers map
  journal evidence to transactions and use the existing passes.

## Rules

For every entry and currency, total debit minor units must equal total
credit minor units. Currencies never offset each other.

| Record | Requirement | Reason code when violated |
| --- | --- | --- |
| Entry | non-empty, unique `ID` | `entry_missing_id`, `entry_duplicate_id` |
| Entry | non-zero `OccurredAt` | `entry_missing_occurred_at` |
| Entry | non-empty `Source` | `entry_missing_source` |
| Entry | at least one line | `entry_no_lines` |
| Entry | `Reverses` names another present entry | `entry_reverses_unknown`, `entry_reverses_self` |
| Entry | `Replaces` names another present entry | `entry_replaces_unknown`, `entry_replaces_self` |
| Line | non-empty `ID`, unique across all lines | `line_missing_id`, `line_duplicate_id` |
| Line | `EntryID` of a present entry | `line_missing_entry_id`, `line_unknown_entry` |
| Line | non-empty `AccountID` | `line_missing_account_id` |
| Line | currency of three uppercase ASCII letters | `line_missing_currency`, `line_invalid_currency` |
| Line | `Direction` is `debit` or `credit` | `line_invalid_direction` |
| Line | `Amount` in minor units greater than zero | `line_non_positive_amount` |
| Entry totals | each currency's debit and credit totals fit in int64 | `currency_total_overflow` |
| Entry totals | each currency's debits equal its credits | `currency_unbalanced` |

The currency shape is strict so `usd` and `USD ` cannot silently form
separate balances; codes are not checked against the ISO 4217 list.

### Correction links

A link target must be another entry in the same input. An unknown target is
invalid, not a warning, because a correction whose original cannot be
inspected cannot be audited. To validate a window of a larger journal,
include the linked originals in the input.

A linked entry must balance on its own. Validation does not check that a
reversal mirrors its target's lines, that a target is reversed or replaced at
most once, or that link chains are acyclic. Those are correction policies
that belong to the caller.

## Results

- One `Result` per distinct non-empty entry ID, sorted by entry ID.
- `Totals` are sorted by currency. They include every line of the entry whose
  currency, direction, and amount are valid, even if the line has other
  problems. A currency that overflows is omitted from `Totals`.
- `Status` is `invalid` when any reason other than `currency_unbalanced`
  applies, `unbalanced` when only `currency_unbalanced` applies, and
  `balanced` otherwise.
- Findings for an entry without an ID, or a line whose entry is missing or
  unknown, are in `Report.Reasons`.
- Reasons are sorted by code, entry ID, line ID, currency, and position.
  `Position` is the 1-based index in the entries slice (`entry_*` codes) or
  lines slice (`line_*` codes), and is omitted for aggregate codes.
- `Validate` never modifies its input.

## Diagnostics

A reason carries a code plus entry ID, line ID, a validated currency code,
and a position. Reasons and `Reason.String()` never contain account IDs,
sources, raw currency or direction values, amounts, or totals. Amounts appear
only in `Result.Totals`.
