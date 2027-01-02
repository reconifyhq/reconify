---
name: reconify-engine-cli
description: Resolve Reconify CLI behavior from the installed binary. Use when choosing commands, flags, formats, schemas, or exit-code handling.
---

# Reconify Engine CLI

## Resolve the installed contract

```bash
reconify capabilities
reconify COMMAND --help
reconify schema NAME
reconify config schema
```

Start with `capabilities`, then load only the help or schema for the branch being implemented. The
CLI decision is complete when the chosen command, flags, format, schema identifier, and exit policy
all appear in the installed contract.

## Keep streams separate

Result data goes to stdout or `--out`. Diagnostics, warnings, validation messages, and progress go
to stderr. Use `--error-format json` when a caller needs the
`reconify.engine.diagnostic.v1` contract, and branch on documented exit codes rather than message
text.

## Recover from structured diagnostics

Under `--agent` (or `--error-format json`) stderr carries one `reconify.engine.diagnostic.v1`
envelope, after any `warning:` lines. Branch on `diagnostic.code`, then read `details`:

| Code | Exit | Recover with |
|---|---|---|
| `CONFIG_INVALID` | 2 | `details.errors` is a list of `{path, message}`; fix each `path` in `reconify.yaml`, then rerun `config validate`. `details.warnings` lists unknown keys with their `path` and `did_you_mean`; a misspelled key is often the cause. `details.pairs` lists the pair names when several exist and `--pair` was omitted. |
| `USAGE_ERROR` | 2 | The command line is wrong, not the config. Apply `details.did_you_mean` when present, otherwise run the command named in `suggestions` (`reconify COMMAND --help`); `details.usage` is the usage line. |
| `INPUT_LIMIT_EXCEEDED` | 2 | The input breached a safety limit: `details.limit` (for example `max_rows` or `xlsx.max_unzip_bytes`), `details.value`, `details.max`, `details.source`. Report it; only the user may raise or disable a limit (`limits` in `reconify.yaml`, or `--max-rows`-style flags). `reconify capabilities` lists every limit and its `--agent` default. |
| `INPUT_MIXED_CURRENCY` | 2 | One amount column mixes currency symbols or codes: `details.source`, `details.column`, `details.row` (header is row 1), `details.first`, `details.found`. `$`, `£`, `¥`, and `₩` are shared by several currencies, so they also conflict with a code such as `USD`. Ask the user which currency applies, then set `parser.currency`, split the file, or map `currency_col`; do not strip symbols yourself. |
| `INPUT_STATEMENT_INVALID` | 2 | An `ofx`, `camt053`, or `mt940` file is not a readable statement: `details.format`, `details.file`, `details.line`, `details.reason` (`malformed`, `doctype_forbidden`, `depth_exceeded`, `unsupported_document`, `charset_unsupported`, `extra_precision`). For `extra_precision` a stated balance has more decimals than `parser.multiplier` holds: raise it. Otherwise report it and ask for a fresh export from the bank; a `doctype_forbidden` file was refused on purpose, so do not edit it to get past the check without the user's say-so. |
| `ROW_PARSE_ERROR` | 2 | One row's date, amount, or financial cell is empty or does not parse: `details.source`, `details.row` (the physical row: the header is row 1, or `parser.header_row`), `details.sheet` for XLSX, `details.column`, `details.value`, `details.reason`. If many rows fail, fix the mapping or `date_layout`. If the row is not a transaction (a draft, a memo line), ask the user before setting `parser.on_row_error: skip`, then report `summary.inputs[].skipped_rows`. |
| `VERIFICATION_FAILED` | 2 | Read the failing checks in the `verify` output on stdout. |

`config validate` also succeeds for a config with unknown keys: read `warnings` in its JSON output and
correct each `path`, because an unknown key has no effect. `config validate --strict` fails on them instead.

A usage error is never an Engine fault: do not retry it unchanged or report it as a bug.

## Shortcuts

`reconify inspect INPUT` also reads OFX/QFX, camt.053, and MT940 bank statements, which need no
column mapping, and shows their fixed fields. It detects the separator of a `.csv`, `.tsv`, or `.txt` file and reports a
non-comma one as `delimiter`; `reconify inspect INPUT --delimiter ";"` overrides detection.
It finds a header below title lines in a CSV or XLSX file and reports `header_row` (the physical row)
when it is not row 1; `--header-row N` overrides detection. For a workbook it lists every sheet under
`sheets` with a `layout` (`table` for transactions, `report` for a P&L or trial balance), and a
`sheet_without_transactions` warning names the transaction sheets when the first sheet has none.
`reconify config infer LEFT RIGHT` takes the two files positionally; `--left`/`--right` remain
valid, and mixing the two forms is a `USAGE_ERROR`. `reconcile` and `verify` default `--pair` when
the config defines exactly one pair; pass it explicitly when there are several.

## Find duplicate payments in one file

```bash
reconify duplicates payments.csv --source SOURCE
reconify duplicates payments.csv --auto --format csv --out duplicates.csv
```

`duplicates` scans a single file, with no counterpart, for the same payment made twice. It reads the
file with a source from `reconify.yaml` (`--source`, optional when the config has one source) or with
columns inferred from the file (`--auto`). It prints `reconify.engine.duplicates.v1`
(`reconify schema duplicates`): groups, each with the `rule` that formed it, a `score`, and the file,
sheet, and row of every member.

| Rule | Groups rows that | Needs |
|---|---|---|
| `exact` | share a non-empty key | `ref_col` or `group_col` (or `--key`) |
| `fuzzy` | have the same sign, amounts within `--amount-tolerance-minor`, dates within `--date-window`, and counterparty names at least `--name-threshold` similar | `name_col` (or `--name-col`) |

By default every rule the source supports runs; `--rule exact` or `--rule fuzzy` selects one. Fuzzy
groups never chain: every row lies within the tolerance and window of every other row. Each row is
compared with at most `--max-candidates` others, and `summary.candidate_limit_hits` above zero means
some pairs were not compared: raise the limit or tighten the window before concluding a file is clean.
With `--auto`, a reference or counterparty column that inference is not confident about only disables
the rule that needs it; an ambiguous date or amount fails with `INFERENCE_AMBIGUOUS`, as for `reconcile`.

Finding duplicates exits `0`. Add `--fail-if-duplicates` for a gate: exit `4` (diagnostic
`DUPLICATES_FOUND`) after the report is written. A fuzzy group is a candidate, not a verdict: report
the rows and let the user decide whether a repeat is a real second payment.

## Three-way match purchase orders, receipts, and invoices

```bash
reconify three-way --purchase-orders po.csv --goods-receipts gr.csv --invoices inv.csv --price-tolerance-percent 2
reconify three-way --format csv --out three-way.csv      # files and columns from three_way: in reconify.yaml
```

`three-way` checks each supplier invoice line against its purchase order line and the goods received,
joined by PO number and line number (or item code with `--match-on item`; the default picks line when
every file has a line column). It prints `reconify.engine.three-way.v1` (`reconify schema three-way`).
Columns not set under `three_way.<document>.parser` are detected from header names; before trusting a
result, read `documents.<document>.columns` and `detected` and confirm each field read the column the
user means. A missing column fails with `INPUT_MISMATCH` and lists the headers: set the column in
`reconify.yaml` rather than renaming the file's headers.

| Status | Meaning | Exception |
|---|---|---|
| `not_ordered` | receipt or invoice line with no PO line | yes |
| `not_received` | invoiced, nothing received | yes |
| `quantity_variance` | invoiced more than received or ordered, beyond tolerance | yes |
| `price_variance` | unit price outside tolerance, currency mismatch, or line total ≠ quantity × unit price | yes |
| `not_invoiced` | open PO line | no |
| `matched` | none of the above | no |

`issues` lists every problem on a line; the status is the most severe. Tolerances default to `0`;
each pair (`--price-tolerance-percent`/`--price-tolerance-minor`,
`--quantity-tolerance`/`--quantity-tolerance-percent`) allows the larger limit. Quantities and unit
prices are exact decimal strings, and unit prices are in minor units per unit. Exceptions exit `0`; add
`--fail-if-exceptions` for a gate: exit `4` (diagnostic `THREE_WAY_EXCEPTIONS_FOUND`) after the report
is written. Report variances with their rows and deltas; whether to pay is the user's call.

## Read a report sheet

```bash
reconify cells pnl.xlsx --sheet "P&L"
reconify cells pnl.xlsx --sheet "P&L" --range A40:H120 --max-cells 2000
```

A sheet `inspect` reports with `layout: report` (a P&L, balance sheet, trial balance, budget) is not a
transaction list: do not map it as a source. `cells` prints `reconify.engine.cells.v1`
(`reconify schema cells`): each non-empty cell with `ref`, `type` (`number`, `date`, `text`, `bool`,
`error`), cached `value`, `display`, `formula`, and `number_format`; `merged` ranges once with their
value; `hidden_rows` and `hidden_columns`. Read labels down the side and periods across, and quote
totals from their cached values.

- Formulas are not evaluated. A cell of type `empty` with a `formula` has no cached value
  (`formulas_without_values` counts them): say so; do not compute the value yourself and present it as
  the file's.
- Hidden rows and columns are still returned. Mention them when a total depends on them.
- At most `--max-cells` cells come back. When `truncated` is true, read on with `--range` starting at
  the row of `truncated_at`.
- A non-workbook input is `INPUT_MISMATCH`; the input limits apply as for `inspect`.

## Verify the deliverables

```bash
reconify --agent verify
```

`verify` checks `reconify.yaml`, `result.json`, and `explanation.json` together and prints a
`reconify.engine.verification.v1` checklist (`reconify schema verification`): the config validates,
each source's `file_pattern` resolves and matches its mapping, a fresh run reproduces the summary
counters in `result.json`, and `explanation.json` equals `reconify explain result.json`. Each check
is `pass`, `fail`, or `skip`; a missing artifact is skipped unless `--result` or `--explanation`
names it. Exit `0` means every check passed or was skipped; exit `2` means a check failed, with
`CONFIG_INVALID` for an invalid config and `VERIFICATION_FAILED` for any other failing check. Fix the first failing check and rerun; do not hand-edit an artifact to satisfy it.

## Choose the retained artifact deliberately

| Need | Choose |
|---|---|
| Complete, stable document for review or diffing | `json`, `--result-mode all`, `--deterministic` |
| Bounded-memory event stream | `ndjson` or `csv` |
| Lower encoding pressure while retaining one JSON document | `json-stream` |
| Interactive inspection of a small result | `table` |

The `amount_date_one_to_one` pass emits a usual `match` for a unique pair and
`ambiguous_group` with reason `multiple_amount_date_candidates` for competing rows.
`--fail-if-exceptions` exits 4 when any ambiguous group is present.

Every format reports grouped (`one_to_many`), `many_to_many`, and `subset_sum` events, including
`ambiguous_group`, `subset_sum_ambiguous`, and `subset_sum_skipped`, so no format drops them. In
`csv` they are rows whose `type` is the event name and whose trailing `group_key`, `left_ids`,
`right_ids` (`;`-joined; `|` between `subset_sum` alternatives), `left_total_minor`,
`right_total_minor`, `group_reason`, and `alternative_count` columns describe the whole group; the
single-row `right_*` columns stay empty. In `table` each event is one row with `N rights` and the
right IDs in the note. Read CSV columns by name, since new columns are appended at the end.
`--result-mode exceptions_only` keeps their diffs, ambiguous groups, and skipped searches in every
format.

`json` and `table` buffer the result. `ndjson` and `csv` remain bounded with result size;
`json-stream` releases encoded structs early but still accumulates one JSON document. Confirm the
chosen behavior against `capabilities` and command help for the installed build.

Financial-enabled runs add `financial_effect_match`, `financial_effect_diff`, `financial_unchecked`,
`settlement_match`, and `settlement_diff` events plus financial counters in `summary`. Use
`exceptions_only` to retain financial and settlement differences while suppressing clean financial
matches and unchecked findings. `--fail-if-exceptions` also fails for those differences.

## Understand the agent profile

`--agent` selects machine-readable defaults and exception-focused result emission. It fits callers
that consume differences as events. A retained complete result uses explicit `--format` and
`--result-mode all`; explicit flags override the profile defaults.

CLI work is complete when a representative invocation produces data in the declared format,
diagnostics remain on stderr, and the caller handles every exit code it opted into.
