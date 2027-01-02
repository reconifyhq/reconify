---
name: reconify-engine-config
description: Configure Reconify from real input files. Use when creating or correcting reconify.yaml, mapping columns, setting tolerances, or selecting matching passes.
---

# Reconify Engine Config

Treat the installed binary and the input profiles as the sources of truth.

## 1. Load the contract

```bash
reconify capabilities
reconify config schema
```

This checkpoint is complete when the build exposes every parser, key, enum, and matching pass the
planned config requires.

## 2. Profile every source

```bash
reconify inspect INPUT
```

For each source, record candidate mappings, ambiguity flags, representative values, and the exact
date layout. This checkpoint is complete when every configured column points to an observed header
and every date layout comes from the profile or a verified sample.

## 3. Establish mapping and policy

When a config already exists, repair it instead of rewriting it. Preserve the original as
`reconify.yaml.bak`, profile every source first, and change only the mappings the profiles
contradict or `validate` and `check-source` reject. Report what you preserved and why, alongside
what you changed.

Apply these rules together with the schema:

- Resolve `file_pattern` relative to the config file.
- Bank statements need no column mapping. For an OFX/QFX, ISO 20022 camt.053, or MT940 file, set
  only `parser.type` (`ofx`, `camt053`, `mt940`; the `parser.input_types` entry in `capabilities`
  lists them and their extensions). Each entry is read into fixed fields listed under
  `parser.statement_fields`, and `inspect` shows their values. Point a `*_col` key at another of
  those fields only when the default does not match the other source (for example
  `ref_col: end_to_end_id` or `date_col: value_date`); delimiter, date layout, and decimal keys are
  rejected. camt.053 marks pending entries `status: PDNG`; add
  `filter: [{column: status, equals: BOOK}]` when the user wants booked entries only. When one
  camt.053 entry is a batch the other source lists payment by payment, set
  `parser.statement.split_batches: true`. A file that is not a readable statement fails with
  `INPUT_STATEMENT_INVALID`; report `details.reason` and `details.line` and ask for a fresh export.
  Never strip a DOCTYPE to get past `doctype_forbidden` without the user's say-so.
- Read the field separator from the profile. A profile with `delimiter` (`;`, a tab, or `|`) needs
  `parser.delimiter` set to that value; write a tab as `"\t"` and a pipe as `"|"`. A `.tsv` source
  defaults to tab and a `.csv` source to comma, so a semicolon `.csv` without `delimiter` fails.
  `parser.delimiters` in `capabilities` lists the accepted values. Never rewrite or rename the file
  to change its separator.
- Read the header row from the profile. A profile with `header_row` (the column names sit below a
  title block: a company name, an account number, a period) needs `parser.header_row` set to that
  value; rows above it are skipped. Rows keep their physical numbers, so with `header_row: 4` the
  first data row is row 5 in locations and errors. `header_row` does not drop a total or closing
  line after the data: keep only data rows with a `parser.filter` (for example a `prefix` on the date
  column), or, once the user confirms the line is not a transaction, `on_row_error: skip`. Never
  delete the title lines from the file.
- For a workbook, read `sheets` in the profile and set `parser.sheet` to the transaction sheet. A
  `sheet_without_transactions` warning means the first sheet is a cover, notes, or report sheet:
  profile the sheets it names with `inspect --sheet`. When several sheets each hold transactions
  (`config infer` returns `sheet_candidates`), ask the user which one to reconcile. A sheet with
  `layout: report` is not a source; read it with `reconify cells`.
- Use Go date layouts such as `2006-01-02`.
- A date column with `date_layout_candidates` (`01/02/2006` and `02/01/2006`) has every day at 12 or
  less, so month first and day first read every value and give different dates; its `date_layout` is
  only the first candidate. Choose the layout from evidence: the same rows' dates in the other file, a
  later row with a day above 12 (`inspect --full`), or the user. Never keep the first candidate by
  default; a swapped reading pairs nothing.
- Set `multiplier` from the input unit. Engine amounts and `amount_tolerance_minor` are integers in
  the resulting minor unit.
- When a source has separate debit and credit columns (ledgers, FEC exports), map `debit_col` and
  `credit_col` instead of `amount_col`; the `split` entry under `parser.amount_modes` in
  `capabilities` lists the keys. Set `sign` so money in has the same sign in both sources: a
  ledger's debit on the bank account is the bank statement's credit.
- When a source holds rows that do not belong to the reconciliation (every account of a general
  ledger), add a `parser.filter` instead of rewriting the file. `inspect` lists `value_counts` for
  categorical columns; the run's `summary.inputs` shows how many rows were kept.
- Amounts may carry one leading or trailing currency symbol or ISO 4217 code (`$1,234.56`,
  `1 234,56 €`, `EUR 12,00`, `-$45.00`, `45.00-`); set `decimal` and `thousands` for the number and
  leave the symbol alone. `inspect` reports the symbol or code every row carries as `amount_format.currency` and
  `config infer` as `sources[].currency`; neither writes a config key. A column that mixes symbols
  fails with `INPUT_MIXED_CURRENCY`: ask the user, then split the file or map `currency_col`. Set
  `strict_amounts: true` only when symbols must be rejected.
- When a file does not name its currency, ask the user which one it is in and set `parser.currency`
  (an ISO 4217 code such as `USD`). Otherwise its rows match rows in any currency. A code in
  `currency_col` or in the amount cell wins over it. Never guess the currency from the amounts or
  from `$`, which many currencies use.
- Amounts with more decimals than `multiplier` can hold are rounded, so different amounts can
  match. When `check-source` or a `rounded_rows` warning reports them, raise `multiplier` on every
  source of the pair (and `amount_tolerance_minor` with it), or set
  `parser.on_extra_precision: fail` when the user wants them refused. `three_way.<document>.parser`
  takes `currency` and `on_extra_precision` too.
- A row whose date or amount is empty or unparseable fails the run with `ROW_PARSE_ERROR` naming
  the row and column. When the user confirms such rows are not transactions (draft invoices, memo
  lines), set `parser.skip_blank_amount: true` when only their amount is blank, or
  `parser.on_row_error: skip` for any unparseable row: they are left out of matching and listed
  with their row, column, value, and reason in `summary.inputs[].skipped_rows`. Always tell the
  user how many rows were skipped. Do not use `skip` to hide a wrong mapping or `date_layout`.
- When the user has statement or book balances, declare them under `parser.balance`: `running_col`
  for a balance-after-each-row column, and/or `opening_minor` and `closing_minor` (minor units)
  from the statement header. The summary's `balances[]` then reports opening, movement, and
  closing per source, and `status: diff` with `difference_minor` when closing is not opening +
  movement. Report that difference; never adjust a balance to make it match.
  A running balance alone does not notice an export cut short at either end: when the statement
  header gives the opening and closing balances, set them too. Movement leaves out rows dropped by
  `filter` or `on_row_error: skip`, so such a source reports `diff` whenever rows were dropped;
  explain it with `summary.inputs`.
  Statement files (`ofx`, `camt053`, `mt940`) report their own balances without a `parser.balance`
  block (`opening_from: statement`); OFX states only a closing balance, so set `opening_minor` to
  check it. A statement holding several accounts is `unchecked` with reason `multiple_accounts`.
- Map `ref_col` to the shared transaction identifier. `group_col` is the duplicate-detection key;
  set it only when repeats of a different column are true duplicates. If a bank embeds a
  voucher in the description, set `ref_col` to that description and use `ref_pattern` with a
  first capture group, for example `'(\d{6})$'` for a six-digit suffix.
- When rows settle together under a batch, payout, or payment-run column that is not the
  reference, map it as `settlement_col` on each source and group with `group_by: settlement_key`;
  rows in a batch are then not reported as duplicates. Use `group_by: date` when units are value
  dates. Without any shared key, a bounded `subset_sum` pass can find the rows that sum to a
  total; give it a `group_by` when a unit key exists so each unit is searched on its own.
- Map `name_col` when name-token matching or names in result rows are required.
- Choose one `right` or an ordered `rights` list according to the business flow. A `rights` list
  with more than one source cannot use name-token matching: `name_mode: tokens` and a
  `name_tokens_one_to_one` pass are both rejected by `config validate` (exit 2). Use a single
  `right`, or drop name matching.
- Select matching `passes` from `capabilities`; keep their order intentional. For one right
  source, use `amount_date_one_to_one` for unreferenced rows when the user permits matching
  on amount and date alone. The pass requires unique pairs within the configured tolerances.
  `name_tokens_one_to_one` can run first when the pair uses names independently of references.

When sources expose fees, taxes, commissions, or gross/net amounts, configure the optional
`parser.financials` block after ordinary mappings are proven. Map `gross_col` and `net_col`
together when settlement arithmetic is required. Add named `fields` for parsed financial values and
`expectations` for derived values. Expectation values are minor units; percentage rates are written
as percentages (`1.5` means 1.5%), and percentage bases may reference `gross`, `net`, or another
mapped financial field. Use `components` plus `operation: add` or `subtract` for a settlement
identity. Missing mapped values produce informational `financial_unchecked` findings; invalid
arithmetic or overflow is a configuration/run error.

Set tolerances from business policy. For example, a permitted difference of 2.00 with
`multiplier: 100` becomes `amount_tolerance_minor: 200`. This checkpoint is complete when every
mapping and tolerance has evidence or a named assumption.

## 4. Use inference as evidence when useful

```bash
reconify config infer LEFT RIGHT
```

The positional form is equivalent to `--left INPUT_LEFT --right INPUT_RIGHT`; do not mix the two.
Read the proposal status, reasons, warnings, alternatives, and validation counts. Confirm every
proposed mapping against the profiles before copying it. A `needs_input` proposal routes the uncertain
mappings back to inspection and user policy; it is not a terminal state. A `small_sample` warning
means a file under 100 rows was read in full and judged on every row: the proposal can be `ready`,
but say so when you report the mapping. A `date_layout_tie` warning means a date column read equally
as month first and day first and the other file's dates or the row order chose the proposed
`date_layout`; report the choice. When nothing settles the tie, the proposal is `needs_input` and its
reasons name the column and both layouts. Each `file_pattern` is the input path as given, or relative
to the `--out` file's directory; keep it relative when you save the config next to the inputs.

## 5. Validate and prove every source

```bash
reconify config validate --config reconify.yaml
reconify config check-source --config reconify.yaml --source SOURCE --file INPUT
```

Run `check-source` once per configured source and rerun both checks after every correction. A config
with exactly one pair lets later `reconcile` and `verify` runs omit `--pair`. When validation fails,
fix each entry in `details.errors[]` (its `path` names the field) and rerun. Config
work is complete only when validation and all real-file source checks pass. Report the validated
config path and every assumption that affects matching.
