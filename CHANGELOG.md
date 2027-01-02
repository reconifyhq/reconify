# Changelog

All notable changes to Reconify will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [0.11.0] - 2027-01-02

This release stops changing or interpreting amounts without saying so. Totals from earlier runs stay the same unless a note below says otherwise, but results carry new columns and events.

### Compatibility: check these before upgrading an integration

- **`csv`: four columns are appended and the header grows from 67 to 71** — in order, `rows_rounded`, `rounded_column`, `rounded_value`, `rows_without_currency`. The first 67 columns keep their names, order, and meaning. Reading columns by name needs no change. Update readers that assert the column count, load into a fixed table, or take the last column by position: the last one was `alternative_count` and is now `rows_without_currency`.
- **`csv`: three new values of `type`** — `rounded_row`, `empty_currency`, and `rounded_balance`. They are written before the `summary` row and only when there is something to report. Ignore `type` values you do not know, and do not count rows to count transactions.
- **`ndjson`: a new event `type`, `warning`** — `{"schema": "...", "type": "warning", "data": {"code": "...", "message": "..."}}`, written before the `summary`, which stays the last line. Files without warnings are unchanged. Readers that fail on an unknown `type` must accept or skip it. Branch on `data.code`; `data.message` is text for people.
- **`json` and `json-stream`** — additive only: an optional top-level `warnings`, and optional fields in `summary.inputs[]` and `summary.balances[]`. `summary.inputs` now also appears when a row was rounded or names no currency. Validators that forbid unknown properties need the new schema from `reconify schema result`.
- **`$`, `£`, and `₩` no longer name a currency** — `inspect`, `config infer`, `three-way`, and `INPUT_MIXED_CURRENCY` details report them as written instead of `USD`, `GBP`, and `KRW`, as `¥` already was. An amount column holding both `$10` and `USD 10` now fails with `INPUT_MIXED_CURRENCY`, and a `three-way` line with `$` on one document and `USD` on the other is a `currency_mismatch`. State the currency with `parser.currency: USD` (or `three_way.<document>.parser.currency`) to settle both.

### Added

- **`config validate --strict`** — unknown config keys make the config invalid: exit code `2`, `CONFIG_INVALID`, each key in `details.errors` with its `path`, `message`, and `did_you_mean`. Use it in CI. Without the flag they stay warnings; strict may become the default in the next major release. The MCP tool `validate_config` takes `strict` ([#188](https://github.com/reconifyhq/reconify/issues/188)).
- **`three_way.<document>.parser.currency` and `on_extra_precision`** — the same settings as for sources, for line totals and for documents that do not name their currency ([#187](https://github.com/reconifyhq/reconify/issues/187), [#190](https://github.com/reconifyhq/reconify/issues/190)).

- **State a source's currency** — `parser.currency: USD` gives a currency to the rows of a source that do not name one. A code in `currency_col` or in the amount cell wins. A symbol that several currencies share, such as `$`, is read as the stated currency when that currency uses it, and is a `ROW_PARSE_ERROR` when it does not. The currency is applied before matching, so a source stated as `EUR` against one whose rows say `USD` fails like any other mixed currency. It must be an upper-case ISO 4217 code ([#190](https://github.com/reconifyhq/reconify/issues/190)).
- **Refuse amounts that would be rounded** — `parser.on_extra_precision: fail` makes an amount with more decimals than `multiplier` can hold a `ROW_PARSE_ERROR`, which `on_row_error` then decides. For the opening or closing balance a bank statement states, which is not a row, the file fails with `INPUT_STATEMENT_INVALID`, reason `extra_precision`. The default, `round`, keeps the amounts of earlier releases ([#187](https://github.com/reconifyhq/reconify/issues/187)).

### Changed

- **Warnings about the input are part of the result** — `json` and `json-stream` list them in `warnings`, and `ndjson` writes a `warning` event (`code`, `message`) for each, before the `summary`. The codes are `empty_currency`, `rounded_rows`, `rounded_balance`, `skipped_rows`, and `balance_mismatch`. They were only on stderr before, where they still appear. Warnings about the run itself, such as memory pressure, stay on stderr only.
- **`csv` appends four columns** at the end of the header — `rows_rounded`, `rounded_column`, `rounded_value`, `rows_without_currency` — and three events, `rounded_row`, `rounded_balance`, and `empty_currency`, before the `summary` row. See [Compatibility](#compatibility-check-these-before-upgrading-an-integration).
- **Currency is not guessed from a shared symbol** — `$` was read as US dollars, `£` as British pounds, and `₩` as South Korean won, though several currencies use each. They are now reported as written unless `parser.currency`, or a code in the same cell, says which one it is.
- **Go 1.27.5** — release binaries, the container image, and CI are built with it instead of Go 1.26.12. Building from source with an earlier Go 1.27 release, whose standard library has known vulnerabilities, now downloads 1.27.5 under the default `GOTOOLCHAIN=auto`. The minimum version to build from source is still 1.26.0.

### Fixed

- **Rounded line totals in `three-way` are reported** — a line total with more decimals than `multiplier` can hold was rounded with no trace. `documents.<document>` now carries `rows_rounded` and `rounded_rows`, and `warnings` and stderr name the first cells. A unit price derived from a line total now uses the total as written, so `10.005` no longer matches `10.01` at the default tolerance.
- **Rounded statement balances are reported** — the opening and closing balances of an OFX, camt.053, or MT940 file were rounded with no trace. The entry in `summary.balances` now carries `opening_rounded_from` or `closing_rounded_from` with the balance as written, a `rounded_balance` warning names it, and `explain` reports a `rounded_balance` finding. Balances set under `parser.balance` still take precedence.
- **camt.053 `split_batches` compares exact amounts** — transaction details that add up to the entry only after rounding now fail the entry, as other differences do.
- **Rounded amounts are reported** — an amount with more decimals than `multiplier` can hold (`1.005` with `multiplier: 100`) was rounded with no trace, so two different amounts could match exactly. Each entry of `summary.inputs` now carries `rows_rounded` and up to 100 `rounded_rows` (`file`, `row`, `sheet`, `column`, `value`), a `rounded_rows` warning names the first cells, and `explain` reports a `rounded_rows` finding. Amounts, debit and credit columns, `financials`, and the running balance are covered; trailing zeros (`1.0100`) lose nothing and do not count. `parse`, `duplicates`, and `config check-source` warn too ([#187](https://github.com/reconifyhq/reconify/issues/187)).
- **Unknown config keys are reported** — a misspelled key was ignored and the config called valid. `config validate` and every command that loads the config now warn with the key's path and the closest known key, for example `sources.books.parser.skip_blank_amounts: unknown key, ignored (did you mean "skip_blank_amount"?)`. Under `--agent` or `--error-format json`, `config validate` writes `{"valid", "config", "warnings"}` to stdout, and `CONFIG_INVALID` lists the keys in `details.warnings`. The MCP tool `validate_config` returns the same `warnings`. The exit code is unchanged: use `--strict` to reject such keys. Top-level keys that start with `x-` are not reported ([#188](https://github.com/reconifyhq/reconify/issues/188)).
- **Rows without a currency are reported in the result** — when some rows name a currency and others do not, each source's entry in `summary.inputs` carries `rows_without_currency`, the result carries the `empty_currency` warning, and `explain` reports an `empty_currency` finding. Partitioned runs warned once per partition with partial counts, and runs with grouped passes over several counterparts counted the left source once per pass; both now warn once per source with the full count ([#189](https://github.com/reconifyhq/reconify/issues/189)).

## [0.10.1] - 2026-12-26

### Fixed

- **OFX amounts in another original currency** — a transaction with `ORIGCURRENCY` is now labelled with the statement currency (`CURDEF`), which its amount is already converted to, instead of the currency it was converted from. `CURRENCY`, which marks an amount that was not converted, still sets the transaction's currency. Results for files without `ORIGCURRENCY` are unchanged.

## [0.10.0] - 2026-12-14

### Added

- **References in bank descriptions.** Set `parser.ref_pattern` to a Go regular expression with a capture group to extract a voucher or other reference from `ref_col`. An unmatched cell leaves the reference empty. The reference is available to one-to-one and grouped passes ([#180](https://github.com/reconifyhq/reconify/issues/180)).
- **Amount and date fallback.** The opt-in `amount_date_one_to_one` pass matches unique pairs when either side has no reference. Competing candidates appear in `ambiguous_group` with `reason: multiple_amount_date_candidates` and count toward `--fail-if-exceptions`. The pass uses UTC calendar days and supports one right source with the memory or disk backend ([#180](https://github.com/reconifyhq/reconify/issues/180)).

- **Header below title lines** — CSV and XLSX sources accept an optional `parser.header_row`, the 1-based physical row of the column names (default `1`, at most `1000`), for exports that open with a company name, an account number, a period, or blank lines. Rows above it are skipped as raw lines (in a CSV every line counts, blank ones included), and input limits still apply to them. Rows keep their physical numbers: with `header_row: 4` the first data row is `location.row` 5, and `ROW_PARSE_ERROR` details and `skipped_rows` count the same way, in the memory, disk, and partitioned backends. Transaction IDs keep counting data rows from 1. `inspect` detects the header (the first row of two or more cells, wider than the rows above it, under which a column reads as dates or amounts while its header cell does not) and reports `header_row` when it is not row 1; `--header-row` overrides detection. Separator detection also works under a title block. `config infer` and `config init` write `header_row`, and `capabilities` lists it under `parser.header_row`. `header_row` is rejected for JSON and bank statements. Rows after the table (totals, a closing balance) are left out with `filter` or `on_row_error: skip`. Files whose header is row 1 are unchanged ([#171](https://github.com/reconifyhq/reconify/issues/171)).
- **Workbook sheets in `inspect` and `config infer`** — the profile of an `.xlsx`/`.xlsm` workbook carries `sheet` and `sheets`: every sheet with its `index`, `visible`, `used_range`, `rows`, `columns`, `header_row` (when not 1), and a `layout` hint (`table` for a date and an amount column, `report` for amounts without dates, such as a P&L). When `--sheet` is not given and the first sheet has no transaction columns, `warnings` holds `sheet_without_transactions`, naming the sheets that look like transaction tables. `config infer` tries every table sheet: it proposes `parser.sheet` when one fits, and returns `needs_input` with `sheet_candidates` when several do. `config init` reads the first transaction sheet. All fields are additive: a CSV profile gains only `layout`, and JSON profiles are unchanged. `capabilities` lists the profile fields, layouts, and warning codes under `inspect` ([#170](https://github.com/reconifyhq/reconify/issues/170)).
- **Report sheets as cells** — `reconify cells FILE` and the MCP tool `read_cells` read one sheet of a workbook as a grid of cells, for a P&L, balance sheet, trial balance, or budget. Each non-empty cell carries its `ref`, `type` (`number`, `date`, `text`, `bool`, `error`), cached `value`, `display` text when the number format changes it, `formula`, and `number_format`. Merged ranges are listed once with the value of their top-left cell, and hidden rows and columns are listed. Formulas are not evaluated: a formula saved without a cached value has type `empty` and is counted in `formulas_without_values`. `--sheet`, `--range`, and `--max-cells` (default 10,000; a larger range sets `truncated` and `truncated_at`) select what is read, and the input limits apply, failing with `INPUT_LIMIT_EXCEEDED`. Output is deterministic `reconify.engine.cells.v1` (`reconify schema cells`, listed by `capabilities`) ([#172](https://github.com/reconifyhq/reconify/issues/172)).
- **Settlement units by batch or value date** — a new optional parser key `settlement_col` names the column that identifies a settlement unit (batch ID, payout ID, payment run), and `one_to_many`, `many_to_many`, and `subset_sum` accept `group_by: settlement_key` to group by it. Unlike `group_col`, it plays no part in duplicate detection, so rows that share a batch are no longer flagged as duplicates (or collapsed by `duplicate_policy: merge`/`latest`) just to be grouped. `group_by: date` groups by the parsed calendar day for statements that settle by value date. Validation requires `settlement_col` on every source of a pair that groups by `settlement_key`; `config check-source` checks the column; transactions in results carry `settlement_key`. The partitioned backend routes by `settlement_col`; `group_by: date` runs on the memory backend ([#38](https://github.com/reconifyhq/reconify/issues/38)).
- **`subset_sum` scoped by settlement unit** — an optional `group_by` on the `subset_sum` pass restricts each left row's candidates to right rows with the same non-empty key, so units are searched independently and stay under `max_candidates` ([#38](https://github.com/reconifyhq/reconify/issues/38), [#42](https://github.com/reconifyhq/reconify/issues/42)).
- **`subset_sum_ambiguous` audit fields** — `reason` (`multiple_subsets`), `alternatives_truncated`, and `alternative_matches` (amount and date deltas and agreeing keys per alternative). All additive ([#42](https://github.com/reconifyhq/reconify/issues/42)).

### Changed

- **Grouped, many-to-many, and `subset_sum` events in `csv` and `table`** — both formats now write these events instead of dropping them with an `unsupported_*_events` warning, using the NDJSON event names (`grouped_match`, `grouped_amount_diff`, `grouped_timing_diff`, `ambiguous_group`, `many_to_many_match`, `many_to_many_amount_diff`, `many_to_many_timing_diff`, `subset_sum_match`, `subset_sum_ambiguous`, `subset_sum_skipped`). `csv` appends nine columns at the end of the header — `group_key`, `left_count`, `right_count`, `left_ids`, `right_ids` (`;`-joined, so every right row is identifiable), `left_total_minor`, `right_total_minor`, `group_reason`, `alternative_count` — which are empty for every other event, so runs without group events differ only by those trailing cells; readers that assert the column count or read the last column by position must be updated. `table` prints one summary row per event (`3 rights`, the summed amount, and the right IDs in the note). `--result-mode exceptions_only` keeps diffs, ambiguous groups, and skipped searches in both formats ([#21](https://github.com/reconifyhq/reconify/issues/21)).
- **`subset_sum` candidate lookup is indexed** — right rows are bucketed by `group_by` key and sorted by date, so each left row reads only its unit and `date_window` instead of every right row. Results are unchanged ([#42](https://github.com/reconifyhq/reconify/issues/42)).

### Fixed

- A streaming pair can start with `name_tokens_one_to_one` when its explicit pipeline omits the reference pass. Buffered passes run in configured order ([#180](https://github.com/reconifyhq/reconify/issues/180)).

- A source whose `parser.sheet` is not in the workbook failed with a bare "sheet does not exist"; the error now lists the workbook's sheets.
- `subset_sum_ambiguous` reported up to `max_alternatives + 1` alternatives; it now reports at most `max_alternatives`, and only the right rows of reported alternatives are consumed.
- `subset_sum` ordered equal-magnitude candidates with an unstable sort, so which subsets were reported first did not follow input order.

## [0.9.0] - 2026-12-13

### Added

- **Three-way match** — `reconify three-way` and the MCP tool `three_way_match` check supplier invoice lines against purchase order lines and goods receipts. Files come from `--purchase-orders`, `--goods-receipts`, and `--invoices` or from the new optional `three_way` block of `reconify.yaml` (a config holding only `three_way` needs no sources). Columns are configured per document (`po_col`, `line_col`, `item_col`, `quantity_col`, `unit_price_col`, `amount_col`, `currency_col`, `document_col`) or detected from common header names, and the report records which. Lines are joined by PO number and line number, or item code (`match_on`), ignoring case and leading zeros in line numbers; partial receipts and split invoices are summed. Each line gets one status (`matched`, `price_variance`, `quantity_variance`, `not_received`, `not_ordered`, `not_invoiced`) plus every issue (`invoiced_over_received`, `invoiced_over_ordered`, `price_variance`, `currency_mismatch`, `line_total_mismatch`, ...), exact decimal quantities, a per-invoice-line price check (`match`, `within_tolerance`, `variance`, `unchecked`) with delta and percentage, amounts in minor units, and the file row of every input row. Price, quantity, and line-total tolerances allow the larger of a percentage and an absolute limit. The report also totals each PO, each invoice, and each currency. Output is deterministic `reconify.engine.three-way.v1` (`reconify schema three-way`, listed by `capabilities`) as `json`, `csv`, or `table`. Exceptions exit `0`; `--fail-if-exceptions` exits `4` with the new diagnostic `THREE_WAY_EXCEPTIONS_FOUND`. Fixtures cover a full match, partial receipts, price variance within and above tolerance, an invoice without a PO, and PO lines never invoiced ([#149](https://github.com/reconifyhq/reconify/issues/149)).
- **OFX, camt.053, and MT940 bank statements** — new parser types `ofx` (OFX 1.x SGML and 2.x XML, including `.qfx`), `camt053` (ISO 20022 camt.053, every message version), and `mt940` (SWIFT MT940, with or without block headers) read bank statements without a conversion step or a column mapping. Every entry is read into fixed fields (`date`, `value_date`, `amount`, `currency`, `reference`, `counterparty`, `counterparty_account`, `description`, `type`, `status`, `reversal`, `account`, `statement_id`, `entry_reference`, `end_to_end_id`, `fitid`, `check_number`, `customer_reference`, `bank_reference`, `batch_entry`); `date_col`, `amount_col`, `currency_col`, `ref_col`, and `name_col` default to the first five and may name any field, and `multiplier` defaults to `100`. `type: auto` reads `.ofx`, `.qfx`, `.sta`, `.mt940`, and `.940` by extension, and `inspect` and `config infer` recognize a camt.053 `.xml` from its root element; `config infer` proposes the type alone. camt.053 batched entries are one row by default, or one row per transaction detail with `parser.statement.split_batches: true`. Pending camt.053 entries are kept, with `status` to filter on. The balances the file states (camt.053 `OPBD` or `PRCD` and `CLBD`, MT940 `:60F:`/`:62F:`, OFX `LEDGERBAL`) are reported in `summary.balances[]` with `opening_from`/`closing_from` `statement`, without a `parser.balance` block; configured balances still win, and a file covering several accounts is `unchecked` with reason `multiple_accounts`. Statement files are parsed as untrusted input: a `DOCTYPE` or entity declaration is refused, nesting is capped, and `max_input_bytes`, `max_rows` (entries), `max_cell_bytes` (checked on the byte stream before a text node is buffered), and `max_row_bytes` (one entry) apply. A file that cannot be read as a statement fails with the new `INPUT_STATEMENT_INVALID` diagnostic (exit `2`) naming the format, file, line, and a `reason`; one entry that does not parse is `ROW_PARSE_ERROR`. `capabilities` lists `parser.input_types` and `parser.statement_fields`. Fixture statements in every format reconcile against an equivalent CSV with identical results ([#148](https://github.com/reconifyhq/reconify/issues/148)).
- **Statement balances per source** — `parser.balance` declares a source's balances: `running_col` (the balance after each row, as on most bank statements), and/or explicit `opening_minor` and `closing_minor` in minor units. The summary then reports `balances`, one entry per such source with `opening_minor`, `movement_minor` (the sum of the amounts of the rows that entered matching), `closing_minor`, `computed_closing_minor` (opening + movement), `difference_minor`, and `status` `match`, `diff`, or `unchecked` (with a `reason`). A balance that is not known is omitted, never reported as zero. The running balance is read oldest or newest first (reported as `running_order`) and may be blank on some rows; explicit balances win over it. When closing differs from opening + movement, as when rows are missing or an export is truncated, `reconcile` prints a `balance_mismatch` warning, the table summary adds `balances=bank:diff(-3050)`, and `explain` adds a `balance_mismatch` finding. `--format csv` writes a `balance` event per source before the summary row, with appended `balance_opening_minor`, `balance_movement_minor`, `balance_closing_minor`, `balance_computed_closing_minor`, `balance_difference_minor`, `balance_status`, and `balance_reason` columns (empty when unknown). A running balance alone checks the rows between its first and last balance; set `opening_minor` and `closing_minor` too to catch an export truncated at either end. A balance `diff` does not change the exit code. Movement is tallied in constant memory, in file order, in every backend, including partitioned runs. Runs without `parser.balance` are unchanged ([#136](https://github.com/reconifyhq/reconify/issues/136)).
- **Semicolon-, tab-, and pipe-separated files** — CSV parsers accept an optional `delimiter` (`","` by default; `";"`, `"\t"`, or `"|"`), so French and German exports such as `Date;Libellé;Montant` with `4 150,00` amounts are read without being rewritten. `.tsv` and `.txt` files are read as CSV by extension and with `type: auto`; without `delimiter`, `.tsv` is tab-separated, `.txt` is detected, and `.csv` stays comma-separated. `inspect` detects the separator from the header and first rows (quote-aware, ties go to comma), reports a non-comma one as `delimiter` in the profile, and accepts `--delimiter`; `config infer` and `config init` write it into the proposed parser, and `capabilities` lists `parser.delimiters`. Input limits count columns by the configured delimiter, and partitioned runs stage every source to internal comma-separated spill files, so results are identical in every backend. Comma CSV outputs are unchanged ([#156](https://github.com/reconifyhq/reconify/issues/156)).
- **Split debit and credit columns** — a source parser can map `debit_col` and `credit_col` instead of `amount_col` (mutually exclusive). The amount is `debit - credit` in minor units with the source's `decimal`, `thousands`, and `multiplier`; `sign: credit_positive` gives `credit - debit` for bank statements where credits are money in. A row with both sides non-zero, or both empty, is a parse error. `config check-source` checks both columns, and `capabilities` gains `parser.amount_modes` ([#143](https://github.com/reconifyhq/reconify/issues/143)).
- **`config infer` proposes split columns** — it detects a debit/credit pair from English and French headers (`Debit`/`Débit`, `Credit`/`Crédit`, `Withdrawal`/`Deposit`, `Money out`/`Money in`) and from rows filling one side, reports it as `debit` and `credit` mappings, and chooses each split source's `sign` so its amounts agree with the other file. Header aliases now ignore accents and punctuation and include French ledger names (`Montant`, `Pièce`, `N° pièce`, `Date opération`, `Date écriture`).

- **Row filters** — `parser.filter` keeps only rows matching every condition (`column` plus one of `equals`, `in`, `prefix`), evaluated on trimmed raw values before normalization, identically for CSV, JSON/NDJSON, and XLSX and in every index backend. Excluded rows are not parsed and do not appear in results; IDs keep counting physical data rows. When a source in the run filters, the summary reports `inputs` (`rows_read`, `rows_kept`, `rows_filtered` per source). `config check-source` checks filter columns and reports excluded sample rows; `capabilities` lists `parser.row_filter_operators` ([#144](https://github.com/reconifyhq/reconify/issues/144)).
- **`inspect` value counts** — categorical columns report `distinct_count` and up to 50 `value_counts`, so an agent can propose a filter.
- **How each match was made** — every matched, amount-difference, and timing-difference pair (one-to-one, grouped, and many-to-many, in JSON and NDJSON) carries an additive `match` object: `pass`, `pass_index`, the `keys` both sides agree on, `amount_delta_minor`, `date_delta_days`, and `score` for name-token matches. `reconify explain` adds per-pass `passes` counts and a deterministic `reason` on each paired exception. Results without `match` remain valid ([#145](https://github.com/reconifyhq/reconify/issues/145)).
- **Sheet and row of each transaction**: every transaction in results carries an additive `location` with the `file` as configured (relative to the config directory for `file_pattern`, as passed for explicit paths), the `sheet` for XLSX, the 1-based physical `row` with the header as row 1, and the CSV `line` when a record starts on a different line. Locations are identical in the memory, disk, and partitioned backends, and transaction IDs are unchanged. `--format csv` appends `left_file`, `left_sheet`, `left_row`, `left_line`, `right_file`, `right_sheet`, `right_row`, and `right_line` columns ([#146](https://github.com/reconifyhq/reconify/issues/146)).
- **Go API: journal validation** — the new `engine/journal` package validates caller-supplied double-entry journals. `journal.Validate(entries, lines)` checks that every entry's debit and credit minor units are equal in each currency and reports each entry as `balanced`, `unbalanced`, or `invalid` with per-currency totals and machine-readable reason codes (missing fields, invalid direction, currency, or amount, duplicate IDs, unknown entries, total overflow). Optional `Reverses` and `Replaces` links must name another entry in the input. Results and reasons are sorted deterministically, the input is never modified, and reasons never contain account IDs, sources, or amounts. No CLI command uses it yet ([#45](https://github.com/reconifyhq/reconify/issues/45)).

- **Find duplicate payments in one file** — `reconify duplicates FILE` (a configured `--source`, or `--auto`) and the MCP tool `find_duplicates` scan a single source for the same payment made twice. The `exact` rule groups rows sharing `group_col`/`ref_col`; the `fuzzy` rule groups rows of the same sign with amounts within `--amount-tolerance-minor`, dates within `--date-window`, and counterparty names at least `--name-threshold` similar, so a payment retyped under a new reference is still found. Fuzzy groups never chain beyond the window and tolerance, rows in different currencies never group, and each row is compared with at most `--max-candidates` others (`summary.candidate_limit_hits` reports skipped pairs). Output is deterministic `reconify.engine.duplicates.v1` (`reconify schema duplicates`, listed by `capabilities`): groups with the `rule`, a `score`, and the file, sheet, and row of each member, as `json`, `csv`, or `table`. Duplicates found exit `0`; `--fail-if-duplicates` exits `4` with the new diagnostic `DUPLICATES_FOUND` ([#147](https://github.com/reconifyhq/reconify/issues/147)).
- **`--auto` counterparty detection** — single-file inference (`inference.InferSource`) now proposes a counterparty `name_col` from header synonyms (`Payee`, `Beneficiary`, `Vendor`, `Supplier`, `Merchant`, `Name`, `Tiers`, and the weaker `Description`, `Narrative`, `Libellé`) plus value shape (mostly alphabetic, at least three distinct values). A column is `ready` only when header and values agree; `config infer` for two files is unchanged.

- **Amounts with a currency symbol or code** — one leading or trailing symbol (`$ € £ ¥ ₦ ₹ ₩ ₽` and others) or ISO 4217 code, with or without a space, is ignored when an amount is parsed, with the sign in any position: `$1,234.56`, `-$45.00`, `$-45.00`, `45.00-`, `1 234,56 €`, `-45,00 €`, `EUR 12,00`, `($45.00)`. Two symbols, a symbol in the middle, a bare symbol, or an unknown code stay parse errors. The check reads only the first and last byte of a cell, so plain numeric cells keep their fast path.
- **`INPUT_MIXED_CURRENCY` diagnostic** — a source whose amount column mixes currencies (`$` on one row, `€` on another; `$` and `USD` agree) fails with exit code `2` and names the file, source, column, and row in `details`. `config check-source` reports it too.
- **Source currency in `inspect` and `config infer`** — `inspect` types such columns as `amount` and reports `amount_format.currency` (ISO code, set only when every row carries the same symbol or code) and `mixed_currency`; `config infer` reports it as `sources[].currency`. No config key records it.
- **`parser.strict_amounts: true`** keeps the previous behavior: symbols and trailing minus signs in amounts are parse errors ([#157](https://github.com/reconifyhq/reconify/issues/157)).

- **Skip rows that fail to parse** — `parser.on_row_error: skip` leaves a row whose date, amount, or financial column is empty or unparseable (a draft invoice with a blank amount, a memo line) out of matching instead of failing the whole file. The summary reports `inputs` for the run, with `rows_skipped` and up to 100 `skipped_rows` (`file`, `row`, `sheet` for XLSX, `column`, raw `value`, `reason`) per source, and `rows_kept` counts only rows that entered matching. `reconcile` and `parse` print a `skipped_rows` warning on stderr, the table summary adds `skipped=source:n/read`, `explain` adds a `skipped_rows` finding, and `config check-source` reports bad sampled rows as warnings unless none parse. `--format csv` writes a `skipped_row` event per listed row and appends `rows_skipped`, `skipped_column`, `skipped_value`, and `skipped_reason` columns. `parser.skip_blank_amount: true` skips only rows whose amount (or both debit and credit) is blank, checked before the date so memo lines with no date are skipped too, while every other bad row still fails. Each skipped row reports its `file` as configured. Skipped rows keep their physical row numbers in every backend, including partitioned runs. A column mixing currencies and malformed CSV still fail. The default, `fail`, is unchanged ([#158](https://github.com/reconifyhq/reconify/issues/158)).

### Changed

- **`config infer` is `ready` for small files read in full.** A file with fewer than 100 rows that was read to the end is judged on every row instead of failing the 100-row sample gate, so monthly bank exports of a few dozen lines get a usable config. The `>= 0.90` confidence and `>= 0.10` lead gates are unchanged, and a truncated scan still needs 100 rows. The proposal gains an additive `warnings` array; each small source gets a `small_sample` warning with `successful_rows` and `target_rows` so callers can confirm with the user ([#159](https://github.com/reconifyhq/reconify/issues/159)).
- **Go API:** `config.ParserCfg` and `domain.Summary` now contain slices (`Filter`, `Inputs`), so they are no longer comparable with `==`. Use `reflect.DeepEqual` or compare fields.

### Fixed

- **Day-first dates with every day at 12 or less are no longer read month first.** `inspect` profiled such a column (`01/12/2026` … `11/12/2026`) as `01/02/2006` with `ambiguous: false`, so `config infer` returned `ready` and `reconcile --auto` paired nothing. When several date layouts read exactly the same values, `inspect` now marks the column `ambiguous` and lists them as an additive `date_layout_candidates` (`layout`, `confidence`). `config infer` and `reconcile --auto` settle the tie from the other file (rows that pair by amount or reference agree on the date under one reading only) or from row order (a file crossing a month boundary stays sorted under one reading only), and report the choice as a `date_layout_tie` warning with `column` and `date_layouts`. Otherwise the date mapping is not ready: `config infer` returns `needs_input` naming the column and both layouts, and `reconcile --auto` and `duplicates --auto` fail with `INFERENCE_AMBIGUOUS` instead of guessing. A column with a day above 12, ISO dates, and other unambiguous layouts are unchanged ([#169](https://github.com/reconifyhq/reconify/issues/169)).
- **A row that fails to parse is an input error, not an internal one.** An empty or unparseable date, amount, or financial cell now fails `parse`, `reconcile`, and `duplicates` with the new diagnostic `ROW_PARSE_ERROR` (category `input`, exit `2`, legacy code `config_error`) whose `details` name the `source`, `file`, `row` (header is row 1), `sheet` for XLSX, `column`, raw `value`, and `reason`. It was `INTERNAL_ERROR` with exit `1` and a suggestion to report a bug. The error message is unchanged ([#158](https://github.com/reconifyhq/reconify/issues/158)).
- **`config infer` no longer writes absolute paths into `file_pattern`.** Each pattern is the input path as given; with `--out` it is relative to the output file's directory (absolute only for inputs outside it). Saved configs keep working after the directory is moved and no longer leak local directory names. The proposal's `sources[].file` reports the same value. Go callers can set `inference.Options.PatternDir` through `InferWithOptions` ([#160](https://github.com/reconifyhq/reconify/issues/160)).
- **`config infer` uses the other file to find the reference.** A column whose values recur in a column of the other file now counts as reference evidence as strong as a known header, so a ledger `Pièce`, `Doc`, or any unaliased column holding the bank's `Reference` values is proposed as `ref_col` and can be `ready`. The evidence is the column's distinct shared values divided by its non-empty rows, compared after trimming and case-folding. A column that trivially agrees (`Devise` = `EUR` in both files) scores near 0, and the date and amount columns are never candidates. Two columns with equally strong evidence still return `needs_input` ([#152](https://github.com/reconifyhq/reconify/issues/152)).
- **Account numbers are no longer proposed as the amount.** `config infer` halves the amount confidence of identifier-like headers (`Compte`, `Account`, `N°`, `Code`, `ID`), so a numeric account column such as `512000` no longer ties with real amount columns.
- **Decimal-comma amounts without a thousands separator** (`1234,56`) were profiled as decimal `.` and thousands `,`, so `config infer` proposed a format that read them 100 times too large. A thousands separator must now split the integer part into groups of three digits.

## [0.8.0] - 2026-12-12

### Breaking

- **Usage errors exit `2`, not `1`.** Unknown commands and flags, wrong argument counts, and invalid flag values (`--top abc`) now exit `2` with diagnostic code `USAGE_ERROR` (category `usage`, legacy code `config_error`) instead of exiting `1` as `INTERNAL_ERROR`. Scripts that matched exit code `1` for these cases must match `2`. See *Changed* below for details.

### Added

- **`reconify verify`** — checks the agent workflow deliverables and prints a `reconify.engine.verification.v1` checklist: `config_valid`, `source_check:<name>` (each `file_pattern` resolved relative to the config file, then the same checks as `config check-source`), `result_present`, `result_reproducible` (a fresh run must reproduce the recorded summary counters, for any result format or mode), `explanation_present`, and `explanation_consistent` (equals `reconify explain`). Exits `0` when every check passes or is skipped and `2` when any check fails: `CONFIG_INVALID` for an invalid config, `VERIFICATION_FAILED` otherwise. It reuses the Agent Protocol exit codes rather than adding one. Published as `reconify schema verification`.
- **`RECONIFY_TRACE_FILE`** — when set, every `reconify` process appends one JSON line (`argv`, `exit_code`, `duration_ms`, `diagnostic_code`) to that file on exit. Write failures never change output or exit codes.
- **Structured validation errors** — `CONFIG_INVALID` diagnostics from config validation carry `details.errors`, an array of `{path, message}`. Under `--agent` or `--error-format json` the human `is invalid` listing is no longer written to stderr; the JSON envelope is the only stderr output.
- **`reconify config infer LEFT RIGHT`** accepts the two files positionally. Mixing positional files with `--left`/`--right` is a usage error.
- **Default `--pair`** — `reconcile` and `verify` use the only pair when the config defines exactly one. With several pairs, the `CONFIG_INVALID` diagnostic lists them in `details.pairs`.
- **`reconify mcp`** — a stdio MCP server (`reconify-engine`) exposing `capabilities`, `inspect_file`, `infer_config`, `validate_config`, `check_source`, `reconcile`, `reconcile_auto`, `get_summary`, `list_exceptions`, `explain_result`, and `verify_workspace`. Results stay in files; `get_summary` and `list_exceptions` stream them with pagination. No new module dependencies.
- **Agent hooks** — `npx @reconifyhq/skills --hooks` installs Claude Code hooks that validate `reconify.yaml` after each edit and block completion until `reconify verify` passes. They merge into existing settings, are idempotent, and can be disabled with `RECONIFY_HOOKS=off`.
- **Agent eval harness** — `reconify-eval` records an Engine trace, agent usage (turns, tokens, cost), efficiency, ten graders, and a root-cause failure label per trial; adds `compare` and `summarize`, `--tag`, `--hooks`, `--artifacts`, and a `candidate+hooks` release arm. The corpus gains messy, scale, repair, and ask-user scenarios (009–015) with a deterministic fixture generator. `make check-fast`, `make eval-smoke`, and a label-gated `agent-evals` workflow are new.
- **Skill drift lint** — `make check` fails when a skill documents a `reconify` command or flag that does not exist.
- **Input limits for untrusted files** — an optional `limits` block (`max_input_bytes`, `max_rows`, `max_columns`, `max_cell_bytes`, `max_row_bytes`, `xlsx.max_unzip_bytes`, `xlsx.max_xml_bytes`, `xlsx.max_sheets`) with matching flags on `inspect`, `parse`, `config infer`, `config check-source`, `reconcile`, and `verify`. CSV and JSON limits are enforced on the byte stream before a record is buffered; XLSX archives are checked from the zip directory before anything is inflated, closing the zip-bomb path through excelize's 16 GB default. A breach exits `2` with the new `INPUT_LIMIT_EXCEEDED` diagnostic (`details.limit`, `value`, `max`, `source`, `file`, `row`). Limits are listed in `capabilities`, `config schema`, and the diagnostic schema. Without `--agent` nothing changes unless limits are configured; under `--agent` conservative defaults apply to columns, cell and row size, XLSX unzip size, and sheet count, and an explicit `0` disables any of them.
- The published diagnostic schema allows the `usage` and `verification` categories, and `capabilities` lists `verify`, `schema verification`, and the `USAGE_ERROR` and `VERIFICATION_FAILED` codes.
- **Container image** — each release publishes `ghcr.io/reconifyhq/reconify:<version>` and `:<major>.<minor>` (plus `latest` for stable releases) for `linux/amd64` and `linux/arm64`, with an SBOM and signed build provenance. The image is distroless and static, runs as non-root user `65532` in `/work`, and works with `--network none --read-only` ([#139](https://github.com/reconifyhq/reconify/issues/139)).
- **Linux arm64 release binary** — `reconify-linux-arm64` is published alongside the existing platforms.
- **No network access at runtime** is now a documented guarantee, enforced by a test that rejects any CLI package importing HTTP, TLS, RPC, or SMTP packages (except audited dependencies that make no network calls) and by a CI job that reconciles inside the image with networking disabled.

### Changed

- **Usage errors now exit `2` with `USAGE_ERROR`** instead of exiting `1` as `INTERNAL_ERROR`. This covers unknown commands and flags, wrong argument counts, and invalid flag values (`--top abc`). The diagnostic has category `usage`, legacy code `config_error`, `details.usage`, `details.did_you_mean` when a close command or flag exists, and a suggestion naming `reconify <command> --help`. Scripts that matched exit code `1` for these cases must now match `2`. Bare group commands (`reconify config`) still print help; an unknown subcommand under them is now a usage error rather than silently printing help.
- Commands that accept no positional arguments now reject them as usage errors instead of ignoring them.
- Release builds report the version without the tag's `v` (`reconify --version` and `capabilities` print `0.8.0`, not `v0.8.0`), are built with `CGO_ENABLED=0 -trimpath`, and take the release notes from this changelog.
- The Go toolchain is pinned once, by the `toolchain go1.26.12` line in `go.mod`, and moves to the supported Go 1.26 line (Go 1.25 is out of support). CI, benchmarks, releases, and the container builder all use it ([#93](https://github.com/reconifyhq/reconify/issues/93)).

### Security

- **excelize v2.11.1** — fixes GO-2026-6452, GO-2026-6674, GO-2026-6677, GO-2026-6679, GO-2026-6681, GO-2026-6684, GO-2026-6685, GO-2026-6688, and GO-2026-6689 in XLSX handling (panics and unbounded memory or CPU on crafted workbooks). excelize v2.11.1 requires Go 1.26, so the minimum Go version is now **1.26.0** and CI builds with Go 1.26.12 (Go 1.25 is no longer supported upstream).

### Fixed

- **Stable event order** — `duplicate` groups, `unmatched_right` rows, ambiguous groups, `source_summary` events, and rows replayed under `duplicate_policy: latest` were emitted in map-iteration order, so repeated runs over the same files produced different bytes. They now follow input row order (duplicate groups by first occurrence) in every format and execution path, including the disk and partitioned backends.
- **`--deterministic` with `--format json`** — the flag was silently ignored because the result-mode wrapper hid the writer's setter. It now takes effect, and deterministic ordering sorts by source and numeric row (`left-2` before `left-10`). Formats that cannot honor the flag still warn on stderr.

## [0.7.0] - 2026-08-30

### Added

- **Financial effects and settlement reconciliation** — optional `parser.financials` configuration supports fixed, percentage, fixed-plus-percentage, and component-sum expectations in minor units, with gross/net settlement checks, dependency validation, exact rounding, and overflow protection ([#131](https://github.com/ReconifyHQ/reconify/pull/131), [#132](https://github.com/ReconifyHQ/reconify/issues/132)).
- **Financial result events** — reconciliation outputs now support `financial_effect_match`, `financial_effect_diff`, `financial_unchecked`, `settlement_match`, and `settlement_diff` across JSON, JSON-stream, NDJSON, CSV, and table formats.
- **Financial CI and agent workflows** — financial differences participate in `exceptions_only`, `--fail-if-exceptions`, explanations, published schemas, and the canonical Reconify agent skills.

### Changed

- Financial findings are additive to ordinary matching; a fee or settlement discrepancy does not reclassify a normal transaction match.
- The `@reconifyhq/skills` package and Reconify Engine release metadata are prepared for minor version `0.7.0`.

## [0.6.0] - 2026-08-24

### Added

- **`subset_sum` matching pass** — matches one left row against a combinatorially bounded subset of right rows summing within tolerance, for settlement workflows with no reliable shared key. Includes candidate filters, branch-and-bound pruning over mixed-sign amounts, ambiguity detection, and a candidate limit; the pass, its events, and its config keys are published in the capabilities contract, the config schema, and the result and explanation schemas ([#38](https://github.com/ReconifyHQ/reconify/issues/38), [#42](https://github.com/ReconifyHQ/reconify/issues/42)).
- **Agent skill release gate** — `reconify-eval release` evaluates the working-tree skills package against an explicitly published baseline and a no-skill control over the same corpus, with seeded arm randomization, explicit per-agent model selection, retained trial workspaces, resume, experiment provenance, arm comparisons, and a verdict. Available as `make eval-release BASELINE_VERSION=x.y.z`.
- **Semantic result grading in the evaluator** — a trial's classification now compares a normalized event multiset against the independently verified answer key, so a config that produces the right summary counters through the wrong matching is graded as a failure. The counter equality check remains as the `assertions_match` diagnostic, and `exact_match` remains reported rather than gating.
- **Skill routing table** — `reconify-engine-reconcile` now states which situation belongs to which skill, and that it owns the end-to-end sequence and delegates for detail rather than handing off the whole task.
- **Repair workflow for existing configs** — the reconcile and config skills describe preserving the original `reconify.yaml`, then diagnosing with `config validate`, `config check-source`, and `reconcile` in that order, because each detects a different class of failure. `config check-source` takes an explicit `--file` and therefore cannot detect a stale `file_pattern`; only `reconcile` resolves the pattern.
- **Ambiguity tiers** — the skills now separate values proven by the files, safe defaults that are recorded as assumptions, and decisions that require the user because plausible readings produce different matching outcomes, such as a repeated reference read as a duplicate versus a one-to-many settlement group.

### Changed

- **Agent artifact convention** — the skills now produce `reconify.yaml`, `result.json`, and `explanation.json`. The previous `agent-result.json` and `agent-explanation.json` names were evaluator-specific and no longer ship to users; the evaluator accepts either name so packages published before this release remain comparable in a release matrix.
- **Neutral evaluation task prompt** — the evaluator's task wrapper states the business problem and the required artifacts instead of dictating the command sequence it is meant to be measuring.
- **Agent final report** — the reconcile skill now requires a fixed report: config, result, and explanation paths, the pair reconciled, the summary counters, every assumption tagged with its tier, unresolved warnings, and the commands used to verify.

### Fixed

- `subset_sum` events were dropped in the batch CLI drain path.
- Streaming ambiguous-match counters could go negative because right rows were decremented once per alternative instead of once per unique row.
- Zero eligible candidates was reported as `candidate_limit_exceeded`.
- An empty subset could satisfy a large tolerance and register as a match.
- The batch summary dropped ambiguity-consumed right-row amounts from `TotalDiscrepancy` instead of tracking them as ambiguous.
- `candidate_filters` with every field explicitly false was indistinguishable from unset and silently ignored.
- Branch-and-bound pruning only handled non-negative amounts, so `same_sign: false` could miss valid mixed-sign subsets.
- The token-buffer pressure warning did not fire for `subset_sum`-only streaming runs.
- Bounded skills-package extraction in the release gate so a malformed archive cannot exhaust local disk.

## [0.5.0] - 2026-08-22

### Added

- **Reconify Engine Agent Protocol v1** — defines the stable discovery, inspection, configuration, execution, diagnosis, and evaluation contract for agents integrating with an installed Reconify Engine.
- **`reconify capabilities`** — emits `reconify.engine.capabilities.v1`, allowing agents and scripts to discover supported commands, formats, matching passes, result modes, schemas, diagnostic codes, and exit codes from the installed binary.
- **Published Engine schemas** — `reconify schema` now exposes versioned contracts for capabilities, reconciliation results, structured diagnostics, file profiles, config proposals, explanations, and evaluation scenarios.
- **Structured diagnostics** — `--error-format json` emits `reconify.engine.diagnostic.v1` envelopes on stderr with stable codes, categories, structured details, and remediation suggestions.
- **Canonical Engine agent skills** — `@reconifyhq/skills` now installs the complete `reconify-engine-reconcile`, `reconify-engine-cli`, `reconify-engine-config`, `reconify-engine-debug`, `reconify-engine-performance`, `reconify-engine-bootstrap`, and `reconify-engine-ci` workflows, plus deprecated `reconify-*` compatibility adapters.
- **Engine agent evaluation corpus** — eight graded fixtures under `evals/` that measure how well an external coding agent can configure the Engine from a natural-language problem description: missing payment, duplicate, settlement fee, timing difference, one-to-many, many-to-many, multi-provider, and ambiguous reference. Each scenario publishes a `reconify.engine.eval-scenario.v1` contract (`reconify schema eval-scenario`) naming its inputs, reference config, expected result, and asserted summary counters. Candidates are graded on reconciliation behavior rather than YAML text, through four gates: `valid`, `runs`, `summary_match`, and `exact_match`. Every scenario also ships counter-examples that must *not* reproduce the expected result, so the corpus proves it discriminates on every `make check` ([#109](https://github.com/ReconifyHQ/reconify/issues/109)).
- **Global `--agent` execution profile** — defaults errors to structured JSON and reconciliation output to NDJSON with `exceptions_only`, while preserving explicit flag overrides and rejecting interactive commands with a structured alternative ([#107](https://github.com/ReconifyHQ/reconify/issues/107)).
- **`reconcile --auto`** — confidence-gated zero-config reconciliation from exactly two input files, with the inferred YAML and mapping confidence embedded in structured run metadata for reproducibility ([#112](https://github.com/ReconifyHQ/reconify/issues/112)).
- **`reconify explain`** — reads JSON, JSON-stream, or NDJSON reconciliation results and emits deterministic `reconify.engine.explanation.v1` findings with bounded top exception events; no reconciliation or subjective severity is added.
- **`reconify config infer`** — non-interactively proposes a confidence-gated `reconify.yaml` from two input files. It emits `reconify.engine.config-proposal.v1` with mappings, alternatives, validation counts, and YAML; `--out` writes only ready proposals. `reconify schema config-proposal` prints the published schema.
- **Sample-row validation for `config check-source`** — checks the first 10 data rows by default for date and amount parsing errors. Use `--rows 0` for headers only or set a bounded custom sample size.
- **`reconify inspect FILE`** — deterministically profiles a CSV, JSON, NDJSON, XLSX, or XLSM file before a `reconify.yaml` mapping exists: format, per-column type inference (date layouts, amount formats, ambiguity flags), and representative sample values. Emits `reconify.engine.profile.v1` to stdout (`reconify schema profile` prints the published schema). Scans 1,000 rows by default; `--full` performs an exact scan. `--sample-values` controls how many distinct raw values are included per column (`0` disables). Part of the Reconify Engine Agent Protocol v1 roadmap (AP-5).
- **`--fail-if-exceptions` flag for `reconcile`** — exits with code 4 after a completed run if any `amount_diff`, `timing_diff`, or unmatched event was emitted. Superset of `--fail-if-unmatched`; when both flags are set and both conditions hold, exit code 4 takes precedence over exit code 3. Useful for strict financial pipelines where any discrepancy (not just a missing match) should fail the process.
- **`group_key` column in `parse` CSV and table output** — `parse --format csv` and `parse --format table` now emit `group_key` as the last column, matching the NDJSON and JSON formats. Note: this shifts nothing but adds a trailing column, so scripts reading CSV by column position are unaffected unless they assert on column count.
- **`left_currency` and `right_currency` columns in `csv` result output** — per-row `match`, `amount_diff`, `timing_diff`, and `unmatched_*` events now carry the transaction currency, so multi-currency reconciliations can be read without switching to JSON or NDJSON. Breaking: the columns are inserted after `left_name` / `right_name`, shifting all later columns — scripts reading the CSV by column position must be updated.
- **`config check-source` available columns hint** — when a required column is missing, the command now prints the available column names from the input file's header to stderr, so the user does not have to inspect the file separately.

## [0.4.1] - 2026-07-16

### Added

- **Partition-level parallel reconciliation** — partition workers now process independent partitions concurrently and publish results through a bounded, disk-backed queue while preserving deterministic final-writer ordering.
- **Partition queue controls** — `--partition-workers`, `--partition-queue-capacity`, and `--partition-max-chunk-mb` configure concurrency and temporary result chunk limits for the partitioned backend.
- **Partitioned parallelism documentation** — documents worker scheduling, spool cleanup, cancellation, queue bounds, and multi-source ordering guarantees.
- **`one_to_many` reconciliation pass** — matches one left transaction against N right transactions by summing amounts; includes ambiguous group detection, monetary invariants, and a `GroupedEventWriter` interface for grouped result emission.
- **`group_by` field for `one_to_many` passes** — defaults to `"reference"`, validated against known built-in keys, and wired into `matchByReferenceOneToMany`.
- **Many-to-many reconciliation pass** — supports matching left and right sets with arbitrary cardinality.
- **Configurable duplicate handling policy (`duplicate_policy`)** — four values: `flag` (default), `keep`, `merge`, `latest`; both batch and streaming paths (including multi-source) respect the policy.
- **Bounded-memory partitioned reconciliation backend** — new internal backend that splits large datasets into memory-safe partitions, enabling reconciliation of datasets that exceed available RAM.
- **Partitioned multi-source reconciliation** — extends the partitioned backend to run across multiple counterpart sources in a single pass.
- **Resource-aware index selection** — automatically selects the memory or disk index backend based on available RAM at runtime; Windows resource probing supported.
- **Reconciliation progress telemetry** — structured lifecycle events and progress reporting emitted to stderr during long-running reconciliations.
- **Configurable result emission modes (`--result-mode`)** — `all` (default), `exceptions_only`, and `summary_only` control which events are written to output, reducing noise for large runs.
- **Preflight quality and security gate** — `make check` now runs dependency audit, formatting, lint, security scan, race-tested coverage, build, and smoke benchmarks as a single local gate before opening a PR.
- **LLM-agent-ready CLI** — adds `--error-format json` for machine-readable error output, meaningful exit codes (0 = success, 1 = unmatched, 2 = validation failure, 3 = fatal error), `--fail-if-unmatched` flag, and `reconify config schema` command to emit the full config JSON schema.
- **Agent skill installer** — `npx @reconifyhq/skills` copies the canonical `.agents/skills/` files into any project; new skills added: `reconify-debug`, `reconify-bootstrap`, `reconify-ci`. Expanded `llms.txt` for LLM discoverability.
- **Benchmark suite** — deterministic and realistic benchmarks for the partitioned backend and multi-source reconciliation scenarios.

### Performance

- Partitioned single-source, grouped, and multi-source reconciliation can use bounded parallel workers without sharing the final result writer.
- Disk index inserts are now batched in transactions, reducing write overhead on large right-side files.
- Reduced disk index match write amplification — match entries are written more efficiently during the match pass.
- Bounded grouped partition reconciliation memory — grouped partitions no longer accumulate unbounded row sets.
- Optimized partitioned duplicate pre-scan — reduces redundant work when deduplicating rows across partition boundaries.

### Fixed

- Grouped partition sort failures are now propagated instead of producing an empty successful partition result.
- Partition workers preserve per-partition telemetry reporting for single-source and multi-source runs.
- Preserved partitioned grouped reconciliation semantics — grouping logic is now correctly applied within each partition boundary.
- Hardened resource-aware index selection — stabilized the probing heuristic and fixed a lint warning in the selection path.
- Hardened telemetry output and lifecycle events — telemetry events are flushed and reported correctly even on early cancellation.
- Hardened reconciliation correctness — addressed correctness risks around match scoring and aggregate accounting.
- Propagate cancellation signals and close sort cursors cleanly to avoid resource leaks on early exit.
- Report telemetry lifecycle failures consistently instead of silently swallowing errors.
- Hardened reconciliation diagnostics and aggregate computation for edge cases in large datasets.

### Refactored

- Split engine and CLI responsibilities — engine packages no longer import CLI concerns, making the library surface cleaner.
- Extracted acyclic packages from the engine to remove import cycles and improve testability.

## [0.3.0] - 2026-06-21

### Added

- **Multi-counterpart reconciliation (`rights`)** — A pair can now reconcile one left source against several ordered counterpart sources, carrying unmatched left rows forward between passes.
- **Per-counterpart output summaries** — JSON, JSON stream, and NDJSON outputs now include source-level breakdowns via `by_source` / `source_summary` alongside the aggregate summary.
- **Explicit one-to-one reconciliation passes** — Pairs can define `passes` with `reference_one_to_one` and `name_tokens_one_to_one` to make the matching pipeline explicit.
- **Benchmark infrastructure** — Added deterministic and realistic benchmark generators, runners, validation helpers, and CI benchmark workflow scaffolding.
- **Pull request template** — Added a GitHub PR template and documented the expected PR workflow for agents.

### Changed

- Clarified multi-counterpart docs, examples, and configuration references, including the distinction between ordered counterpart sources (`rights`) and matching strategies (`passes`).
- Improved reconciliation correctness around explicit pass ordering, duplicate annotation, best-candidate selection, summary accounting, and batch/streaming parity.
- Updated docs links to the current Fumadocs content paths.

### Fixed

- `one_to_many` is no longer accepted as a configured pass type. It is not implemented in v0.3.0 and now fails validation instead of silently behaving like a no-op in batch reconciliation.

### Known Limitations

- Multi-counterpart CLI runs do not yet support `--audit`, `--right-file`, or token-mode streaming reconciliation.

## [0.2.0] - 2026-05-17

### Added

- **`reconify config init`** — Interactive wizard (powered by Huh TUI) that reads source file headers, asks you to map transaction fields, and writes a validated `reconify.yaml`. Flags: `--out` (destination path, default `reconify.yaml`) and `--force` (overwrite existing file).
- **Multi-format input parsing** — The parser now supports JSON arrays (`.json`), NDJSON/JSON-L (`.ndjson`), and Excel workbooks (`.xlsx`, `.xlsm`) in addition to CSV. Format is auto-detected from the file extension when `parser_type` is `auto` or unset.
- **Fumadocs documentation site** — New `docs/` site built with Fumadocs and Next.js, covering getting started, configuration reference, engine internals, and performance.

### Fixed

- Trailing content after a JSON array is now rejected with a descriptive parse error instead of being silently ignored.
- Reconcile audit `hashFile` now captures file size and modification time alongside the SHA-256 hash, surfacing metadata divergence in audit output.
- CSV output fields are sanitised against spreadsheet formula injection — values starting with `=`, `+`, `-`, `@`, `\t`, or `\r` are escaped via `SanitizeCSVField`.

### Changed

- `JSONStreamWriter` documentation clarified: it is not O(1) memory. Use `NDJSONWriter` or `CSVWriter` when memory must stay constant with result size.

## [0.1.1] - 2026-03-23

### Fixed

- Corrected Go module path to `github.com/reconifyhq/reconify` across all import references.

## [0.1.0] - 2026-03-23

### Added

#### CLI Commands
- **`reconify reconcile`** — Core reconciliation command that matches transactions between two CSV sources using a 3-tier matching engine (reference exact match, name token similarity via Jaccard scoring, and duplicate detection).
- **`reconify parse`** — Parse and inspect a single CSV file according to source configuration. Useful for debugging parser setup. Supports `ndjson`, `csv`, `table`, and `json` output formats.
- **`reconify config validate`** — Validate configuration file structure and syntax, checking all required fields.
- **`reconify config check-source`** — Validate a CSV file's column structure against a source definition in the config.
- **`reconify validate`** — Standalone data quality validation for source files before reconciliation. Reports record-level, source-level, and cross-source issues with error/warning severity.

#### Reconciliation Engine
- 3-tier matching algorithm: reference exact match, optional name-token similarity (Jaccard, threshold > 0.5), and duplicate detection.
- Configurable date window (`date_window`) and amount tolerance (`amount_tolerance_minor`) per pair.
- Streaming two-pass architecture: build right-side index in pass 1, match left-side in pass 2, with O(1) memory for matching.
- Throughput of ~91k–105k rows/sec on 20M x 20M reconciliations.

#### Index Backends
- **Memory index** — Hash map backed, fastest performance, default backend.
- **Disk index** — SQLite-backed with WAL journaling for lower RAM usage on large datasets.
- **Auto backend** — Switches between memory and disk based on right-file size threshold (`auto_max_right_file_mb`, default 2048 MB).

#### Output Formats
- `json` — Pretty-printed full result object (best for < 500k rows).
- `json-stream` — Line-by-line JSON encoding with lower GC pressure.
- `ndjson` — One tagged JSON line per event, O(1) memory, crash-safe.
- `csv` — Fixed-schema tab-separated output, O(1) memory.
- `table` — Aligned ASCII table for interactive inspection.

#### Data Validation
- Record-level checks: parseable dates and amounts, valid currency format.
- Source-level checks: currency consistency, duplicate references, empty sources, high rate of empty references.
- Cross-source checks: currency compatibility, date range overlap, row count ratio disparity.
- `--fail-on-warning` flag to treat warnings as errors.
- Validation runs by default before reconciliation (skip with `--skip-validation`).

#### Audit & Reproducibility
- `--audit` flag embeds run provenance in output: SHA-256 file hashes, timestamps, tool version, and pair config snapshot.
- `--audit-fixed-timestamp` freezes timestamp and run ID for byte-identical reruns.
- `--deterministic` flag sorts output sections for stable diff-based audit trails.

#### CSV Parser
- Case-insensitive column lookup with trimmed whitespace.
- Configurable date layout, timezone, decimal/thousands separators.
- Parenthetical negative amount support (e.g., `(1,234.56)`).
- Minor-unit multiplier for currency conversion (e.g., dollars to cents).
- 1 MB read buffer with streaming architecture (`ParseCSVEach`).
- Optional `skip_raw` to skip per-row raw map allocation for memory optimization.
- 1000-entry date parse cache for repeated date values.

#### CLI Flags & Configuration
- Global `--config` / `-c` flag with `RECONIFY_CONFIG` env var fallback.
- Global `--verbose` / `-v` for verbose output.
- `--version` flag for version and build time display.
- `--progress` and `--progress-every` for stderr progress logging on large files.
- `--max-token-buffer` for token-mode unmatched buffer row limit.
- `--left-file` / `--right-file` overrides for explicit CSV paths (bypasses glob patterns).

#### Configuration File
- YAML-based config (`reconify.yaml`) with version, timezone, sources, pairs, and index backend settings.
- Source definitions with file glob patterns, parser type, column mappings, and format options.
- Pair definitions with left/right source references, date window, amount tolerance, and name matching mode.

#### Build & Distribution
- Cross-compilation targets: Linux x86_64, macOS x86_64/ARM64, Windows.
- Version and build time injected via linker flags.
- Usable as a Go library via `config` and `engine` packages.

### Internal

- Module path set to `github.com/reconifyhq/reconify`.
- Saturating uint8 counter for duplicate tracking (capped at 2, memory-efficient).
- Bucket struct optimization: no `time.Time` pointer or redundant reference string in index entries.
- Conditional pass-3 file re-scan only when duplicates are detected.
