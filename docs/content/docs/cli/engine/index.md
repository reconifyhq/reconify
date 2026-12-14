---
title: Reconciliation Engine
description: Transaction normalization, CSV parsing, duplicate detection, and matching internals.
icon: GitCompareArrows
---

# Reconciliation Engine

The engine is a Go package at `engine/`. It is the single source of truth for all reconciliation logic.

## Transaction model

Every record from every source is normalised into a `Transaction`:

```go
type Transaction struct {
    ID        string            // "{source}-{row}" e.g. "bank-1"
    Date      time.Time
    Amount    int64             // always minor units (kobo, cents)
    Currency  string
    Reference string            // payment reference, order ID, etc. — the matching key
    GroupKey  string            // duplicate-detection key, independent of Reference; see group_col below
    Name      string            // description / merchant name
    Source    string            // source name from config
    Raw       map[string]string // original input row/object fields
}
```

**Amounts are always stored in minor units.** A value of `150000` means NGN 1,500.00. The multiplier in the parser config controls the conversion (typically `100` for 2 decimal places).

## Input parser (`parser.go`)

`Parse(sourceName, filePath string, cfg ParserCfg) ([]Transaction, error)`

`ParseEach(ctx, sourceName, filePath string, cfg ParserCfg, fn func(Transaction, int) error) error`

`ParseCSV(sourceName, filePath string, cfg CSVParserCfg) ([]Transaction, error)`

- Column lookup is **case-insensitive**
- CSV and XLSX use the first row as headers
- JSON supports top-level arrays and NDJSON objects
- Decimal and thousands separators are configurable
- Parenthetical negatives are supported: `(1,234.56)` → `-123456`
- Missing optional columns (reference, name, currency) are silently ignored

### Parser config fields

| Field | Required | Description |
|---|---|---|
| `type` | no | `csv`, `json`, `xlsx`, `ofx`, `camt053`, `mt940`, or `auto`; empty defaults to extension inference. The bank statement types need no column mapping |
| `sheet` | no | XLSX sheet name; defaults to the first sheet |
| `date_col` | yes | column name for the transaction date |
| `date_layout` | yes | Go time layout, e.g. `2006-01-02` |
| `amount_col` | yes | column name for the amount |
| `decimal` | no | decimal separator, default `.` |
| `thousands` | no | thousands separator, default empty |
| `multiplier` | yes | converts amount to minor units, typically `100` |
| `ref_col` | no | reference / ID column — the matching key used by Tier 1 |
| `ref_pattern` | no | Go regular expression applied to the trimmed `ref_col` cell. The first capture group becomes the reference. An unmatched or empty capture leaves the reference empty. |
| `group_col` | no | duplicate-detection key, independent of `ref_col`; falls back to `ref_col` when omitted. Use this when several rows legitimately share an identifier (e.g. an invoice paid in installments, all sharing an invoice number) but each has its own unique matching reference. |
| `settlement_col` | no | settlement-unit key (batch ID, payout ID, payment run) selected by `group_by: settlement_key`. Never used for duplicate detection. See [Settlement units](#settlement-units-group_by). |
| `name_col` | no | description / merchant name column |
| `currency_col` | no | currency code column |
| `tz` | no | timezone for date parsing, default `UTC` |

## Matching algorithm (`reconciler.go`)

The reconciler runs two matching tiers, then a separate, non-gating duplicate annotation pass. Every transaction always participates in matching — duplicate rows are never dropped or skipped.

### Tier 1 — Reference exact match

Transactions with matching `Reference` values are compared for amount and date. When more than one right-side candidate shares a reference, the engine picks the **best** candidate, not the first one encountered: an exact match (amount and date both within tolerance) always wins immediately; otherwise the candidate with the smallest amount difference is preferred over one with the smallest date difference, and ties are broken by the smallest diff regardless of where the candidate appears in the input. This best-candidate selection is shared (via `decideMatch`) between the batch and streaming matchers, so both behave identically.

- **Matched**: reference matches, amount within tolerance, date within window
- **Amount diff**: reference matches, date within window, amount outside tolerance
- **Timing diff**: reference matches, amount within tolerance, date outside window

Transactions without a reference are passed to tier 2 (or marked unmatched if name mode is `none`).

### Tier 2 — Name-token similarity (optional)

Activated when `name_mode: tokens` in the pair config. Uses Jaccard similarity on word tokens from the `Name` field. A score strictly greater than the configured threshold is considered a match, subject to the same amount and date tolerances.

The threshold is configurable per pair via `name_match_threshold` (`0 < x < 1`); it defaults to `0.5` when unset. `1.0` is rejected by validation rather than silently accepted: since the comparison is strict and a Jaccard score never exceeds `1.0`, that value would never match anything.

### Duplicate detection (annotation, not a gate)

Duplicate detection runs **after** matching and never filters anything out of it. Transactions in the same source sharing the same `GroupKey` (see `group_col`) are grouped and reported in `Result.Duplicates`, purely for visibility — every transaction, duplicate or not, still participates in Tier 1/Tier 2 matching. This means an invoice paid in three installments (same `group_col` value, three distinct `ref_col` values) shows up as a group of 3 in `Duplicates` while all three rows can independently match. `Summary.DuplicateCount` is a count of transactions across all duplicate groups, not a count of groups.

## Result shape

```go
type Result struct {
    PairName       string
    LeftSource     string
    RightSource    string
    Summary        Summary             // aggregate counts + match rate, across all counterparts
    Matched        []MatchedPair
    UnmatchedLeft  []Transaction
    UnmatchedRight []Transaction
    AmountDiff     []AmountDiffPair    // matched ref, amount outside tolerance
    TimingDiff     []TimingDiffPair    // matched ref+amount, date outside window
    Duplicates     []DuplicateGroup    // annotation only; see "Duplicate detection" above
    Warnings       []string            // non-fatal observations, e.g. empty-currency rows mixed with a non-empty base currency
    BySource       map[string]Summary  // per-counterpart breakdown for 1-N source pairs; nil for single-counterpart runs
}
```

`Summary` carries both `MatchRatePct` (exact Tier 1 matches only, unchanged for backward compatibility) and `ReconciledRatePct` (matched + amount-diff + timing-diff, i.e. every outcome where the two sides were reconciled to each other, just not perfectly). Both are percentages of `max(TotalLeft, TotalRight)`.

`Summary` also carries three additive metadata fields:
- `Currency` — the base currency for monetary totals in this run; empty when all transactions had no currency.
- `ResultMode` — the emission mode applied (`all`, `exceptions_only`, or `summary_only`); empty means `all` (default).
- `RunID` — the telemetry run identifier; empty when telemetry was not active.

These fields are populated at the writer boundary by `WrapWithResultMode` when a non-default mode is configured. Classification counts and monetary totals in `Summary` always reflect the full reconciliation, regardless of which events were suppressed.

`BySource` is populated only when a pair has multiple counterparts (`rights`, see below); for an ordinary single-`right` pair it stays nil/empty and the top-level `Summary` is the only number that exists, so single-counterpart consumers are unaffected.

## Config file format

The CLI reads a YAML config file. The engine package exposes the same configuration model to Go callers.

```yaml
version: 1
timezone: Africa/Lagos

index:
  backend: auto                # memory | disk | auto | partitioned
  spill_dir: /tmp/reconify     # optional for disk/auto/partitioned
  auto_max_right_file_mb: 2048 # optional threshold for auto
  partition_count: 32          # partitioned only; 0 selects adaptively
  max_memory_mb: 8192           # optional resource safeguard; 0 is uncapped
  max_temp_disk_mb: 16384       # optional resource safeguard; 0 is uncapped

sources:
  bank:
    file_pattern: ./data/bank-statement.csv
    parser:
      type: csv
      date_col: Date
      date_layout: "02/01/2006"
      amount_col: Amount
      decimal: "."
      thousands: ","
      multiplier: 100
      ref_col: Reference
      name_col: Description

  stripe:
    file_pattern: ./data/stripe-export.csv
    parser:
      type: csv
      date_col: created
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 1        # Stripe already uses minor units
      ref_col: id
      name_col: description

pairs:
  default:
    left: bank
    right: stripe
    date_window: 2d
    amount_tolerance_minor: 0
    name_mode: none
```

### Index backend options

- `memory` (default): highest throughput, right-side index must fit in RAM.
- `disk`: stores right-side index in a temporary SQLite file; lower RAM, slower point lookups.
- `auto`: picks `disk` when right file size is above `auto_max_right_file_mb`.

When `max_memory_mb` or `max_temp_disk_mb` is configured, `auto` evaluates
resource estimates in memory, disk, partitioned order and records the selected
backend, reason, estimates, and fallback reasons in structured output. Actual
free space is checked for temporary storage. These are resource safeguards, not
throughput guarantees; an unmet estimate fails the run explicitly.

## 1-N source reconciliation

A pair can reconcile its `left` source against several counterparts in an explicit, ordered sequence instead of a single `right` source. Use `rights` instead of `right`:

```yaml
pairs:
  bank_vs_multiple:
    left: bank
    rights: [stripe, paypal]
    date_window: 1d
    amount_tolerance_minor: 0
```

`right` and `rights` are mutually exclusive; config validation requires exactly one of them. `Pair.Counterparts()` is the single helper every consumer (CLI and engine) uses to read the resolved list — for an ordinary `right: stripe` pair it returns `["stripe"]`, so single-counterpart configs are completely unaffected by this feature.

**Passes run in the order listed, and order is a deliberate configuration choice.** Each counterpart is matched against the still-unmatched left transactions left over from the previous pass: `bank` rows that match in `stripe` are consumed there; only the remainder is checked against `paypal`. If two counterparts could both match the same left row, the earlier one in `rights` always wins. Left-side duplicate annotation is computed once on the original left set (not once per pass), so a row that survives unmatched across multiple passes is never double-counted in `Duplicates`.

Engine entry points mirror the single-counterpart ones:
- `ReconcileMultiSource` (non-streaming) is the `rights` equivalent of `Reconcile`.
- `ReconcileStreamingMultiSource` (streaming) is the `rights` equivalent of `ReconcileStreaming`. Its first pass streams the left file from disk exactly like `ReconcileStreaming` does; unmatched-left rows are buffered in memory and replayed against each subsequent counterpart's freshly built index. It does not support name-token matching: both `name_mode: tokens` and an explicit `name_tokens_one_to_one` pass return an error.
- Every multi-source entry point (`ReconcileMultiSource`, `ReconcileStreamingMultiSource`, and the partitioned variants, including their telemetry wrappers) rejects name-token matching, whether requested via `name_mode: tokens` or a `name_tokens_one_to_one` pass, so a pass is never skipped silently. Config validation rejects the same combination for pairs with more than one `rights` counterpart, so `reconify validate` catches it before a run.
- `ReconcilePartitionedMultiSourceWithOptions` (bounded-memory) stages the left CSV once, partitions each counterpart with the same resolved selector, and carries unmatched left rows through on-disk manifests between ordered passes. `ReconcilePartitionedMultiSourceWithOptionsAndTelemetry` adds the same telemetry options as the single-counterpart partitioned API.

The CLI (`internal/cli/reconcile.go`) calls the existing single-counterpart path unchanged when `len(pair.Counterparts()) == 1`, and switches to the multi-source path for `rights` pairs with more than one counterpart. Explicit `backend: partitioned` uses the disk-backed coordinator; resource-budgeted `auto` can select it when every counterpart is eligible, while no-budget `auto` retains its existing memory/disk behavior. `--audit` is not yet supported in the multi-source path, but `--progress` and `--progress-out` cover every counterpart pass. `--right-file` does not apply because each counterpart resolves its file via its source's `file_pattern`.

Output gets one additive field, `BySource`, giving a per-counterpart breakdown alongside the aggregate `Summary` (see "Result shape" above). Writers that support a breakdown (`json`, `json-stream`, `ndjson`) implement an optional `SourceBreakdownWriter` interface; `csv` and `table` silently omit it, same pattern as the existing optional `RunInfoSetter` interface for `--audit`.

This `rights` behavior is ordered multi-counterpart reconciliation across sources; it is separate from grouped transaction matching within a single source (see `one_to_many` and `many_to_many` below).

## Explicit pass pipelines and grouped passes

By default the engine runs reference matching then optionally name-token matching (via `name_mode: tokens`). For more control, a pair can declare an explicit ordered `passes` list instead:

```yaml
pairs:
  invoices:
    left: ledger
    right: bank
    date_window: 3d
    amount_tolerance_minor: 0
    passes:
      - type: one_to_many
```

Valid pass types:
- `reference_one_to_one` — best-candidate reference matching (same as Tier 1 above).
- `name_tokens_one_to_one` — Jaccard name-token matching (same as Tier 2 above). Cannot be combined with `name_mode: tokens`, and is not supported on pairs with more than one `rights` counterpart (rejected by config validation and by every multi-source engine entry point).
- `amount_date_one_to_one` — opt-in matching by amount and date when at least one row has no reference. See below.
- `one_to_many` — one left transaction settled by N right transactions sharing the same reference (installment payments). See below.
- `many_to_many` — M left transactions reconciled against N right transactions sharing the same grouping key (settlement or payout groups). See below.
- `subset_sum` — one left transaction matched to a bounded subset of right transactions whose amounts sum to it, for settlements with no reliable shared key. Opt-in and bounded. See below.

**`[reference_one_to_one, one_to_many]` pipeline caveat.** The `reference_one_to_one` pass greedily picks the best 1-to-1 candidate for any left row whose reference appears on the right. For same-date installments this means the pass classifies them as `amount_diff` (each installment's amount differs from the invoice total), consuming the left row before `one_to_many` can see it. Use `[reference_one_to_one, one_to_many]` only when some rows are genuine 1-to-1 matches *and* the installments fail **both** amount and date in the ref pass for each individual right row — otherwise use `one_to_many` alone.

When `passes` is set, `name_mode: tokens` is rejected by config validation — add a `name_tokens_one_to_one` pass explicitly instead.

### `amount_date_one_to_one` pass

This pass pairs remaining rows when at least one side has an empty reference, the signed amounts
differ by no more than `amount_tolerance_minor`, and the UTC calendar days fall within
`date_window`. An omitted or `0d` window requires the same UTC calendar day. Only pairs with
one candidate on each side match. Rows linked by competing candidates are listed together in
`ambiguous_group` (JSON `ambiguous_groups`) with `reason: multiple_amount_date_candidates`.
They count in `ambiguous_group_count` and the ambiguous amount totals and are reserved for
manual review. `exceptions_only` retains these groups and `--fail-if-exceptions` exits 4.

The pass buffers remaining rows for a single counterpart with the memory or disk backend.
Use explicit passes to put it after stronger reference, name, or grouped matches if appropriate.
Streaming runs `reference_one_to_one` first when selected. With no reference pass configured,
`name_tokens_one_to_one` can run first.

### `one_to_many` pass

The `one_to_many` pass handles the case where a single left transaction (e.g. an invoice) is settled by several right transactions sharing the same reference (e.g. installment payments). Instead of 1-to-1 candidate selection, it sums all right rows for a reference and compares the total to the left amount.

**`group_by` key.** By default the pass groups right rows by the `reference` field. Use `group_by` to change the grouping field:

```yaml
passes:
  - type: one_to_many
    group_by: reference   # default — omit to get the same behavior
```

Built-in values: `reference`, `name`, `group_key`, `settlement_key`, `date`. Omitting `group_by` is equivalent to `group_by: reference`. Unknown values are rejected by config validation. See [Settlement units](#settlement-units-group_by) for `settlement_key` and `date`.

**Outcomes:**
- **`grouped_matched`** — sum of right amounts within tolerance, all right dates within window.
- **`grouped_amount_diff`** — sum falls outside tolerance (but dates OK). `DiffMinor = left.Amount - sum(rights)`.
- **`grouped_timing_diff`** — amounts reconcile within tolerance, but at least one right date is outside the window. `DaysDiff` is the max `abs(daysBetween)` across all rights in the group.
- **Both fail** — left stays unmatched, rights are NOT consumed (available for later passes or carry-forward).
- **`ambiguous_groups`** — when more than one left row shares the same reference, grouping is undetermined. All involved rows are emitted as an `AmbiguousGroupPair` and excluded from matching entirely. Resolving ambiguous groups requires manual reconciliation.

**`group_col` / `ref_col` separation for installments.** The duplicate detector uses `group_col` (falling back to `ref_col` when unset). When right-side rows are intentional installments, each has a unique per-row ID but they share the matching reference (`ref_col`). If you leave `group_col` unset, the duplicate detector will flag all installments as a duplicate group. Set `group_col` to a per-row-unique column (e.g. `payment_id`) to avoid this false-positive:

```yaml
sources:
  bank_installments:
    file_pattern: ./data/installments.csv
    parser:
      type: csv
      date_col: date
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 100
      ref_col: invoice_number   # shared by all installments for one invoice
      group_col: payment_id     # unique per row — prevents false-positive duplicates
```

**Extended monetary invariant.** Ambiguous amounts count toward `TotalDiscrepancy` separately from ordinary unmatched amounts:

```
TotalDiscrepancy = UnmatchedAmountLeft + UnmatchedAmountRight + AmountDiffTotal
                 + AmbiguousAmountLeft + AmbiguousAmountRight
```

**`reconciled_rate_pct` denominator caveat.** The `one_to_many` pass inflates `total_right` because N right rows correspond to one left row. A fully reconciled grouped dataset can report a sub-100% `reconciled_rate_pct` — this is expected. `match_rate_pct` counts only exact 1-to-1 matches (unchanged); `reconciled_rate_pct` includes grouped matched, grouped amount diff, and grouped timing diff outcomes.

**Batch operation.** The `one_to_many` pass requires all rows for a group to be in memory simultaneously. With the `partitioned` backend, the CLI hashes the configured group key and runs the batch operation one partition at a time; otherwise it uses the whole-file in-memory batch path. `--audit` is not yet supported with grouped passes. Every output format reports grouped events: `json` and `json-stream` as `grouped_matched`, `grouped_amount_diff`, `grouped_timing_diff`, and `ambiguous_groups`; `ndjson`, `csv`, and `table` as `grouped_match`, `grouped_amount_diff`, `grouped_timing_diff`, and `ambiguous_group` events. In `csv` they use the trailing group columns and in `table` one summary row each (see [Output formats](../reference/output-formats#csv)).

### `many_to_many` pass

The `many_to_many` pass handles grouped settlements where both systems split the same business event differently. For example, a store ledger may contain separate rows for order sales, refunds, and gateway fees, while a Stripe payout export contains separate payout rows for card payments, refunds, and fees. If all rows carry the same payout reference, the pass reconciles the two groups by comparing totals:

| Store ledger rows | Reference | Amount |
|---|---|---:|
| Order A sale | `payout_123` | 10000 |
| Order B sale | `payout_123` | 8000 |
| Order C refund | `payout_123` | -3000 |
| Stripe fee | `payout_123` | -500 |

| Stripe payout rows | Reference | Amount |
|---|---|---:|
| Card payments total | `payout_123` | 18000 |
| Refunds total | `payout_123` | -3000 |
| Stripe fees | `payout_123` | -500 |

Both sides sum to `14500`, so the output contains one explainable `many_to_many_matched` event with `lefts` and `rights` arrays.

Use it for PSP payout reconciliation, partial payments, marketplace settlements, and fees/refunds/adjustments that are split differently across systems. Good grouping keys include payout IDs, invoice IDs, settlement IDs, payment run IDs, and remittance references.

Configuration mirrors `one_to_many`:

```yaml
passes:
  - type: many_to_many
    group_by: reference   # default; also supports name, group_key, settlement_key, or date
```

**Outcomes:**
- **`many_to_many_matched`** — summed left and right amounts are within tolerance, and group dates are within window.
- **`many_to_many_amount_diff`** — dates are OK, but summed amounts differ beyond tolerance. `DiffMinor = sum(lefts) - sum(rights)`.
- **`many_to_many_timing_diff`** — amounts reconcile within tolerance, but at least one cross-side row date is outside the window. `DaysDiff` is the max `abs(daysBetween)` across the group.
- **Both fail** — all rows stay unmatched and available for later passes.

**What it does not do.** The pass does not search arbitrary combinations of rows that happen to sum to the same amount, and it does not use fuzzy matching. Rows must share the configured group key. With `rights: [stripe, paypal]`, the pass runs against each counterpart in order and carries forward unmatched left rows; it does not reconcile one group across multiple right sources at once.

**Pass-order caveat.** If `reference_one_to_one` runs before `many_to_many` and the grouped rows share the same reference, the reference pass can consume individual rows as matches, amount diffs, or timing diffs before the group pass sees them. Use `many_to_many` alone for settlement groups where the reference is the group key, or use a different `group_by` key such as `name` or `group_key` when the reference pass should run first.

**Performance.** The pass is linear in the number of rows for grouping and summing, but it must hold both side groups in memory. The partitioned backend performs this batch operation per partition; unpartitioned grouped pairs use the whole-file batch path. `--audit` is not yet supported with grouped passes. Every output format reports N:M events (`many_to_many_match`, `many_to_many_amount_diff`, `many_to_many_timing_diff`); `csv` lists every left and right ID in the `left_ids` and `right_ids` columns.

### Settlement units (`group_by`)

A settlement unit is a set of rows that settle together: a payout batch, a payment run, a remittance, or every movement on one value date. The grouped passes (`one_to_many`, `many_to_many`) and, optionally, `subset_sum` read the unit from `group_by`:

| `group_by` | Groups rows by |
|---|---|
| `reference` | `ref_col` (default for `one_to_many` and `many_to_many`). |
| `name` | `name_col`. |
| `group_key` | `group_col`, falling back to `ref_col`. This is also the duplicate-detection key. |
| `settlement_key` | `settlement_col`. Never used for duplicate detection. |
| `date` | The parsed transaction date as a calendar day (`YYYY-MM-DD`, in the source's timezone). |

Use `settlement_col` when the batch identifier is not the row's reference. Before it existed, the only way to group by a batch column was `group_col`, which also drives duplicate detection: every row in a batch was flagged as a duplicate, and `duplicate_policy: merge` or `latest` collapsed the batch to one row before matching. `settlement_col` is independent of both:

```yaml
sources:
  ledger:
    parser:
      ref_col: invoice_number     # matching key, unique per row
      settlement_col: payment_run # rows in one run settle together
  bank:
    parser:
      ref_col: bank_reference
      settlement_col: batch_id    # each side maps its own header
pairs:
  ledger_vs_bank:
    left: ledger
    right: bank
    date_window: 2d
    passes:
      - type: many_to_many
        group_by: settlement_key
```

Config validation rejects `group_by: settlement_key` unless every source in the pair sets `settlement_col`. Rows whose key is empty never join a unit and stay unmatched. Results carry `settlement_key` on each transaction when it is set.

`group_by: date` treats every row on the same day as one unit, for statements that settle by value date. Point `date_col` at the value-date column of each source. Every row of a unit shares the day, so `date_window` has no effect on these units and they never produce timing differences. The partitioned backend routes rows by the raw cell, and two sources may write the same day differently, so `group_by: date` runs on the memory backend (an explicit `backend: partitioned` is rejected with that reason).

The partitioned backend supports `settlement_key` like `group_key`: rows are routed by `settlement_col`. Under the default `duplicate_policy: flag`, partitioning also needs duplicate groups (`group_col`, or `ref_col`) to stay in one partition, so automatic backend selection uses the memory backend unless `duplicate_policy: keep` is set or `group_col` names the same column.

### `subset_sum` pass

The `subset_sum` pass matches one left row to a set of right rows whose amounts sum to it, when the inputs have no reliable shared key. It is a bounded search for small candidate sets, not a general solver: subset sum is NP-complete, so every search has hard limits, and a search that hits one is reported and skipped instead of running long. It never runs unless configured, and it does not change the streaming reference matcher.

```yaml
pairs:
  invoices_vs_bank:
    left: ledger
    right: bank
    date_window: 3d
    amount_tolerance_minor: 0
    passes:
      - type: reference_one_to_one
      - type: subset_sum
        max_candidates: 24     # default 24
        max_subset_size: 8     # default 8
        max_alternatives: 3    # default 3
        timeout_ms: 50         # default 50, per left row
        candidate_filters:     # each defaults to true when the block is omitted
          currency: true
          date_window: true
          same_sign: true
        group_by: settlement_key  # optional; no key scoping when omitted
```

**How it works.** Place it after cheaper passes; it only sees rows they left unmatched. For each left row, in input order:

1. **Candidates.** Right rows not yet consumed that pass every enabled filter: same currency (when both rows have one), within `date_window` (when it is above `0d`), and same sign. With `group_by`, only right rows sharing the left row's non-empty key are considered, so each settlement unit is searched on its own; a left row with an empty key gets no candidates. Right rows are indexed by key and date, so a left row reads only its unit and window rather than every right row.
2. **Limit.** More than `max_candidates` eligible rows skips the row with `subset_sum_skipped` (`reason: candidate_limit_exceeded`). Tighten the filters or add `group_by` to bring units under the limit.
3. **Search.** Branch-and-bound over subsets of up to `max_subset_size` rows, pruning branches whose reachable sums cannot land within `amount_tolerance_minor` (correct for mixed signs when `same_sign: false`). Rows with equal magnitudes keep input order, so results are reproducible. A search that passes `timeout_ms` stops with `subset_sum_skipped` (`reason: timeout`). Because the timeout is wall-clock, a run close to it can differ between machines; set limits that finish well inside it.
4. **Outcome.**
   - Exactly one subset: `subset_sum_matched` with `left`, `rights`, and `match` (`amount_delta_minor`, `date_delta_days`, and the agreeing `keys`, including the `group_by` key when set). The rows are consumed.
   - Several subsets: `subset_sum_ambiguous` with `reason: multiple_subsets`, up to `max_alternatives` `alternatives`, one `alternative_matches` entry per alternative, and `alternatives_truncated: true` when more subsets exist than were reported. The left row stays unmatched. The right rows of the reported alternatives are consumed so a later left row cannot claim them silently; their amount counts toward `ambiguous_amount_right`.
   - No subset: the left row stays unmatched and no right row is consumed.

Skipped and unmatched left rows, and unconsumed right rows, remain available to later passes and are reported as unmatched at the end. The summary counts `subset_sum_matched_count`, `subset_sum_ambiguous_count`, and `subset_sum_skipped_count`; matched subsets count toward `reconciled_rate_pct`.

**Limits.** The partitioned backend does not run `subset_sum`; the CLI uses the memory or disk backend. Every output format reports subset events, including `subset_sum_ambiguous` and `subset_sum_skipped`, which `--result-mode exceptions_only` keeps. Choosing limits: the work per left row grows with the number of subsets of up to `max_subset_size` drawn from at most `max_candidates` rows, so raise `max_subset_size` before `max_candidates`, and narrow candidates with filters and `group_by` first.

## Progress and heartbeat telemetry

The engine has an additive telemetry API for long-running jobs:

```go
err := engine.ReconcileStreamingWithTelemetry(ctx, "bank_vs_stripe", "bank", "stripe",
    leftPath, rightPath, leftParser, rightParser, pairCfg, index, writer, 0,
    engine.TelemetryOptions{Sink: func(event engine.TelemetryEvent) error {
        // Encode or forward the event. Returning an error disables telemetry only.
        return nil
    }, HeartbeatEvery: 30 * time.Second})
```

`TelemetryEvent` records `progress` and wall-clock `heartbeat` events for batch
input parsing, right indexing, left matching, duplicate scans, token/grouped
passes, partitioning, and finalization. It includes the run ID, RFC3339 timestamp, source/counterpart,
stage/status, rows, rate, elapsed time, optional totals/percentage/ETA, and
best-effort RSS, CPU, heap, and GC measurements. Existing
`ReconcileStreamingWithProgress` callbacks remain supported through an adapter.
Telemetry is observational: a sink error disables that sink after reporting it
once and never changes matching or result-writer behavior.

