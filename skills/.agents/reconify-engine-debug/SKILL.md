---
name: reconify-engine-debug
description: Diagnose unexpected Reconify results. Use when counters, exception events, duplicates, or grouped matches disagree with the expected business scenario.
---

# Reconify Engine Debug

Trace the first unsupported assumption; preserve the original config and result as evidence.

## 1. Gather first-line evidence

```bash
reconify verify --config reconify.yaml --pair PAIR
```

Read the failing checks before reading any events. `result_reproducible` failing means the retained
`result.json` is stale or the run is not deterministic: regenerate it before trusting its counters.
`explanation_consistent` failing means `explanation.json` does not describe that result: regenerate
it. A `source_check` failure points at the mapping or `file_pattern` that no longer fits the file.
When every check passes, the artifacts are sound and the cause is in the mapping or policy.

## 2. Read the result contract and explanation

```bash
reconify schema result
reconify explain RESULT > explanation.json
```

For NDJSON, inspect individual events as well as the final summary. Each paired event's `match`
names the pass that made it, the keys both sides agree on, and the amount and date deltas; the
explanation's `passes` counts outcomes per pass. Each transaction's `location` gives the file, sheet, and row to
open when checking a row against its source. This checkpoint is complete when
the unexpected counter is tied to concrete event rows and source names.

## 3. Trace symptom to cause

| Symptom | First evidence to test |
|---|---|
| Everything unmatched | Both `ref_col` mappings contain the same identifier domain; both date layouts parse |
| Similar `amount_diff` values | A documented fee or FX policy explains the magnitude |
| `financial_effect_diff` events | The mapped field, expectation form, percentage base/rate, tolerance, and sign operation explain the difference |
| `settlement_diff` events | Gross, net, and configured effect components do not satisfy the declared settlement identity |
| `financial_unchecked` events | The field is mapped but no expectation is configured; treat it as informational unless the business requires a rule |
| `summary.balances[].status` is `diff` | Rows are missing from the export, filtered, or skipped (`summary.inputs`), or it was truncated; with `running_col`, compare `running_order` with the file and check the balance column uses the amount's sign |
| Rows match but the files' totals differ | `summary.inputs[].rounded_rows` lists amounts with more decimals than `multiplier` holds; raise `multiplier` on both sources |
| A setting seems to do nothing | `config validate` names keys it does not know, such as misspelled ones |
| Amounts in different currencies match | `summary.inputs[].rows_without_currency` counts rows that name no currency; map `currency_col` or state `parser.currency` |
| Amounts differ by a factor of 100 | Both source multipliers express the same minor unit |
| `amount_diff` where one amount is the other negated | A split debit/credit source uses the `sign` that gives money in the counterpart's sign |
| One- or two-day `timing_diff` events | A documented settlement delay explains the offset |
| Duplicate events | The mapped reference is unique, or the config intentionally groups repeats; `reconify duplicates FILE` checks a single file for repeats by key or by amount, date, and name |
| `ambiguous_group` with reason `multiple_amount_date_candidates` | Check the listed rows against the evidence or narrow the date and amount tolerances. The pass leaves the group for manual review. |
| Ambiguous groups | The chosen group key and pass express the real cardinality. In `csv` and `table` they are `ambiguous_group` rows listing every left and right ID (`left_ids`, `right_ids`; the note in `table`) |
| `subset_sum_ambiguous` or `subset_sum_skipped` events | `alternatives`/`alternative_matches` show the competing subsets; `reason` says why a row was skipped. A `group_by` key or tighter `candidate_filters` narrows each search |
| Every row of a batch reported as a duplicate | The batch column is mapped as `group_col`; map it as `settlement_col` and group with `group_by: settlement_key` |
| A pair you did not expect | Its `match.pass` and `match.keys` show which pass paired it and on what; a later, looser pass may be claiming rows |
| Empty names | Each parser maps the intended name column |

This checkpoint is complete when one mapping, parser rule, pass, or business policy explains the
observed rows.

## 4. Prove the correction

Reduce the inputs to the smallest fixture that retains the symptom. Correct the mapping or parser
first; change a tolerance only after identifying the exact rows it would newly absorb and confirming
they are the same transaction.

Then rerun:

```bash
reconify config validate --config reconify.yaml
reconify config check-source --config reconify.yaml --source SOURCE --file INPUT
reconify reconcile --config reconify.yaml --pair PAIR --format json \
  --result-mode all --deterministic --out corrected-result.json
reconify explain corrected-result.json > corrected-explanation.json
```

Debugging is complete when the reduced fixture proves the correction, the full run preserves all
expected counters, and the report names the causal config change. A lower match rate is acceptable;
silencing an unverified financial difference is not.

Financial differences are independent of ordinary matching. Do not widen `amount_tolerance_minor` to
hide a fee or settlement discrepancy; correct the financial expectation or source mapping instead.

When the correction ends the task, promote the corrected artifacts to `result.json` and
`explanation.json`, require `reconify verify` to pass, and report them using the completion
checklist in `../reconify-engine-reconcile/SKILL.md`.
