# Reconify

[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Reconify is an open-source Go CLI and library for reconciling financial records from banks, payment service providers, ledgers, and spreadsheets.

It normalizes rows from different systems, matches transactions using explicit rules, and reports the evidence needed to investigate exceptions:

- exact matches;
- missing records on either side;
- amount and timing differences;
- duplicate groups; and
- grouped settlements such as one-to-many and many-to-many payouts.

## Install

Install Reconify from a release binary, a container image, with Go, or from source. Release binaries are published for macOS (Apple Silicon and Intel), Linux (amd64 and arm64), and Windows (amd64). The container image is published for Linux (amd64 and arm64).

Before installing, check whether Reconify is already available and identify a directory on `PATH` that is appropriate for this machine. Do not install a binary for a different operating system or CPU architecture.

### Release binaries

Find every release on the [Reconify releases page](https://github.com/ReconifyHQ/reconify/releases), or use the latest-release URLs below after confirming the target matches the machine.

#### macOS (Apple Silicon)

~~~bash
curl -L -o reconify https://github.com/ReconifyHQ/reconify/releases/latest/download/reconify-darwin-arm64
chmod +x reconify
sudo mv reconify /usr/local/bin/
reconify --version
~~~

#### macOS (Intel)

~~~bash
curl -L -o reconify https://github.com/ReconifyHQ/reconify/releases/latest/download/reconify-darwin-amd64
chmod +x reconify
sudo mv reconify /usr/local/bin/
reconify --version
~~~

#### Linux (amd64)

~~~bash
curl -L -o reconify https://github.com/ReconifyHQ/reconify/releases/latest/download/reconify-linux-amd64
chmod +x reconify
sudo mv reconify /usr/local/bin/
reconify --version
~~~

#### Linux (arm64)

~~~bash
curl -L -o reconify https://github.com/ReconifyHQ/reconify/releases/latest/download/reconify-linux-arm64
chmod +x reconify
sudo mv reconify /usr/local/bin/
reconify --version
~~~

#### Windows (amd64)

~~~powershell
Invoke-WebRequest -Uri "https://github.com/ReconifyHQ/reconify/releases/latest/download/reconify-windows-amd64.exe" -OutFile "reconify.exe"
~~~

Move `reconify.exe` into a directory on `PATH`, then open a new terminal and verify it:

~~~powershell
reconify --version
~~~

On Unix-like systems, prefer a user-writable directory already on `PATH`; use elevated privileges only when necessary. If there is no compatible release binary, use the Go installation below only after confirming that Go is installed.

### Go install

~~~bash
go install github.com/reconifyhq/reconify/cmd/reconify@latest
~~~

Make sure your Go binary directory is on `PATH`, then verify the installation:

~~~bash
reconify --version
reconify capabilities
~~~

### Build from source

~~~bash
git clone https://github.com/ReconifyHQ/reconify.git
cd reconify
go mod download
make build
./reconify --version
~~~

The build uses linker flags for version and build time.

### Container image

Each release publishes `ghcr.io/reconifyhq/reconify` for `linux/amd64` and `linux/arm64`:

| Tag | Points to |
| --- | --- |
| `0.8.0` | That exact release |
| `0.8` | The latest `0.8.x` release |
| `latest` | The latest stable release |

Prereleases are published under their full version only. The image is a static, distroless image with no shell. It runs as the non-root user `65532`, uses `/work` as its working directory, and has `reconify` as its entrypoint. Mount your files at `/work` and run with networking off and a read-only root filesystem:

~~~bash
docker run --rm --network none --read-only \
  -v "$PWD:/work" \
  ghcr.io/reconifyhq/reconify:0.8 reconcile --agent --out result.json
~~~

- The container user must be able to write to the mounted directory. On Linux, files it writes are owned by uid `65532` with mode `0600`; add `--user "$(id -u):$(id -g)"` to write them as your own user instead.
- Commands that need a temporary directory also need `--tmpfs /tmp` under `--read-only`: the disk and partitioned index backends (unless `index.spill_dir` points into `/work`), `verify`, and `--audit` written to stdout.
- `reconify --version` and `reconify capabilities` report the image's release version.

Images carry OCI labels, an SBOM, and signed SLSA build provenance. Verify an image with:

~~~bash
gh attestation verify oci://ghcr.io/reconifyhq/reconify:0.8.0 --owner reconifyhq
~~~

<details>
<summary>Install the agent skills</summary>

If you are driving Reconify from a coding agent, install the guided workflows too:

~~~bash
npx @reconifyhq/skills
~~~

This installs the canonical workflows and tool-specific adapters into:

~~~text
.agents/skills/   # tool-agnostic workflows
.claude/skills/   # Claude adapters
.codex/skills/    # Codex adapters
~~~

The package includes workflows for reconciliation, bootstrapping, configuration, CLI usage, debugging, performance, and CI. The canonical names are `reconify-engine-*`; the older `reconify-*` names remain compatibility adapters.

For an unfamiliar task, read [AGENTS.md](AGENTS.md), [llms.txt](llms.txt), and the `reconify-engine-reconcile` workflow. The installed CLI exposes its current machine-readable contract through:

~~~bash
reconify capabilities
reconify config schema
reconify schema result
reconify schema diagnostic
reconify schema verification
~~~

</details>

### Where Reconify writes files

Reconify reads local files. Your config controls input paths through `file_pattern`, `--left-file`, and `--right-file`. When using the disk index backend, Reconify writes temporary SQLite-backed index files to `index.spill_dir` or the system temporary directory.

**No network access at runtime.** Reconify makes no network calls: there is no telemetry upload, update check, or license call, and progress and trace output (`--progress-out`, `RECONIFY_TRACE_FILE`) go to local files. `reconify mcp` talks over stdio. This is why the container image works with `--network none`. CI keeps it true: a test fails if any package in the CLI imports an HTTP, TLS, RPC, or SMTP package, except audited dependencies that make no network calls (excelize uses `net/http` only to detect picture content types), and the container job runs a real reconciliation with networking disabled.


## Quickstart

Create a configuration interactively:

~~~bash
reconify config init
~~~

For a hand-written configuration, map each source to its input columns and define the pair to compare:

~~~yaml
version: 1
timezone: UTC

sources:
  ledger:
    file_pattern: "data/ledger/*.csv"
    parser:
      type: csv
      date_col: Date
      date_layout: "2006-01-02"
      amount_col: Amount
      multiplier: 100
      ref_col: Reference
      name_col: Description

  psp:
    file_pattern: "data/psp/*.csv"
    parser:
      type: csv
      date_col: Date
      date_layout: "2006-01-02"
      amount_col: Amount
      multiplier: 100
      ref_col: Reference
      name_col: Description

pairs:
  ledger_vs_psp:
    left: ledger
    right: psp
    date_window: "1d"
    amount_tolerance_minor: 0
    name_mode: none
~~~

Then validate and run it:

~~~bash
reconify config validate --config reconify.yaml
reconify reconcile --config reconify.yaml \
  --pair ledger_vs_psp --format json --out result.json
~~~

See the [configuration reference](docs/content/docs/cli/reference/config.mdx) for every key, default, and validation error, and [examples/reconify.yaml](examples/reconify.yaml) for a larger configuration with resource budgets, multiple counterpart sources, grouped passes, and parser options.

## Inputs and normalization

When the payment reference is embedded in a bank description, set `ref_col: Description` and
`ref_pattern: '(\d{6})$'` to extract a six-digit voucher number at the end of the cell. For rows
without a usable reference, opt in to `amount_date_one_to_one`. It matches unique pairs within
the configured amount and date tolerances and reports competing candidates for review. A pair
with `name_col` on both sources can also start with `name_tokens_one_to_one`.

Sources can read CSV, JSON, NDJSON, XLSX, and XLSM files, and OFX, ISO 20022 camt.053, and MT940 bank statements. Set `type: auto` or omit `type` to infer the parser from the file extension; `.csv`, `.tsv`, and `.txt` are read as CSV, `.ofx` and `.qfx` as `ofx`, and `.sta`, `.mt940`, and `.940` as `mt940`. Legacy `.xls` files are not supported; save them as `.xlsx` or `.csv` first.

Bank statements need no column mapping. `type: ofx`, `type: camt053`, or `type: mt940` reads every entry into fixed fields (`date`, `value_date`, `amount`, `currency`, `reference`, `counterparty`, `description`, `status`, `account`, and more), maps `date`, `amount`, `currency`, `reference`, and `counterparty` by default, and reports the balances the file states (camt.053 `OPBD`/`CLBD`, MT940 `:60F:`/`:62F:`, OFX `LEDGERBAL`) under `balances` without a `parser.balance` block. Point `ref_col` at another field, such as `end_to_end_id`, to match on it. Statement files are parsed as untrusted input: one that declares a `DOCTYPE` or entities is refused with `INPUT_STATEMENT_INVALID`, and the input limits below apply. See the [parser reference](docs/content/docs/cli/reference/parsers.mdx#bank-statements).

CSV sources may be separated by commas, semicolons, tabs, or pipes. Set `delimiter: ";"` for the semicolon exports of French and German banks and accounting tools (where `,` is the decimal separator), `delimiter: "\t"` for tabs, or `delimiter: "|"`. When `delimiter` is unset, `.tsv` files are tab-separated, `.txt` files have their separator detected from the header and first lines, and every other file, `.csv` included, stays comma-separated. `reconify inspect` detects and reports the separator of any delimited file, and `config infer` writes it into the proposed parser.

Exports often open with a title block (a company name, an account number, a period, a blank line) before the column headers. Set `parser.header_row` to the 1-based physical row of the header (default `1`) for a CSV or XLSX source, and the rows above it are skipped; in a CSV, every line counts, blank ones included. Row locations and errors keep counting physical rows, so the first data row under a header on row 4 is row 5. `reconify inspect` detects the header and reports `header_row` when it is not row 1 (`--header-row` overrides it), and `config infer` and `config init` write it. Rows after the table (a total, a closing balance) are not skipped by `header_row`: keep only the data rows with a `filter` (for example a `prefix` on the date column), or set `on_row_error: skip` to leave rows whose date or amount does not parse out of matching.

A workbook may hold several sheets. `reconify inspect` lists every sheet with its size, header row, and a `layout` hint: `table` for a transaction list (date and amount columns) and `report` for a P&L, balance sheet, or trial balance. When the first sheet holds no transactions (a cover or notes sheet), it warns with `sheet_without_transactions` and names the sheets that do, and `config infer` proposes `parser.sheet` for the one transaction sheet, or returns `needs_input` naming each candidate when there are several.

A report sheet is not a transaction list. `reconify cells FILE --sheet NAME` reads it as a grid of cells: each cell's ref, type, cached value, formula, and number format, plus merged ranges and hidden rows and columns, as `reconify.engine.cells.v1`. Formulas are not evaluated; a formula saved without a cached value is reported as such. At most `--max-cells` cells (default 10,000) are returned, with `truncated` set when there are more, and the input limits apply. The MCP tool is `read_cells`.

Every input row is normalized into a transaction. Amounts are stored as integer minor units: with `multiplier: 100`, `1500.00` becomes `150000`. Dates use Go layouts such as `2006-01-02`, and the parser can apply a configured timezone, decimal separator, and thousands separator. An amount may carry one leading or trailing currency symbol (`$ € £ ¥ ₦ ₹ ₩ ₽` and others) or ISO 4217 code, with or without a space, and a sign anywhere: `$1,234.56`, `-$45.00`, `1 234,56 €`, `EUR 12,00`, `45.00-`. A column that mixes currencies (`$` on one row, `€` on another) fails with `INPUT_MIXED_CURRENCY` naming the row; set `strict_amounts: true` on the parser to reject symbols instead. `reconify inspect` and `config infer` report the symbol or code every row carries as the source `currency`. Several currencies use `$`, `£`, `¥`, and `₩`, so they are reported as written, never guessed; `parser.currency` says which one a file means.

A row whose date or amount is empty or unparseable stops the run with the `ROW_PARSE_ERROR` diagnostic, which names the source, file, row, and column. When such rows are not transactions (draft invoices, memo lines), set `parser.on_row_error: skip`, or `parser.skip_blank_amount: true` to skip only rows with a blank amount: they are left out of matching, a warning is printed, and the summary lists each one with its row, column, raw value, and reason under `inputs[].skipped_rows`.

An amount with more decimals than `multiplier` can hold, such as `1.005` with `multiplier: 100`, is rounded, which can make two different amounts equal. The run warns, and the summary counts the rows in `inputs[].rows_rounded` and lists the cells in `rounded_rows`; set `parser.on_extra_precision: fail` to refuse them instead. The same applies to the opening and closing balances a bank statement states and to `three-way` line totals. When a file does not name its currency, state it with `parser.currency: USD`: otherwise its rows match rows in any currency, and the summary counts them in `rows_without_currency` when other rows do name one. Results in `json` and `ndjson` carry these warnings as well as stderr.

A config key Reconify does not know, such as a misspelled one, has no effect. `reconify config validate` and every command that loads the config warn about it and name the closest known key. In CI, `reconify config validate --strict` rejects it with exit code `2`.

A bank reconciliation starts from the statement and book balances. Declare them per source under `parser.balance`, either as a running-balance column (`running_col: Balance`) or as the stated `opening_minor` and `closing_minor`, and the summary reports each source's opening, movement, and closing balance under `balances`. When the closing balance differs from opening plus the movement of the parsed rows, usually because rows are missing or the export was truncated, the entry has `status: diff` with the `difference_minor`, and a `balance_mismatch` warning is printed.

### Financial effects and settlement checks

Sources may declare additional monetary columns under `parser.financials`. They use the same
normalization rules as `amount_col` and support field, fixed, percentage, fixed-plus-percentage,
and component-sum expectations:

~~~yaml
financials:
  gross_col: Gross
  net_col: Net
  fields: {fee: Fee, tax: Tax}
  expectations:
    fee:
      percentage: {base: gross, rate: 1.5}
      operation: subtract
      tolerance_minor: 1
~~~

Configured cells must be present, non-empty, and valid. Financial findings are independent from
transaction match classification. `financial_effect_diff` and `settlement_diff` are exception
events; mapped fields without an expectation produce informational `financial_unchecked` events.
Sources without `financials` retain the existing output behavior.

Optional mappings include:

- `ref_col` for the reference used by exact matching;
- `group_col` for duplicate detection when several valid rows share a reference;
- `name_col` for optional token matching; and
- `currency_col` for currency metadata and monetary totals.

Run `reconify inspect FILE --format json` to inspect a file before choosing these mappings. Run `reconify parse --config reconify.yaml --source SOURCE --file FILE` to inspect normalized transactions.

## Matching behavior

The default pipeline matches one row on the left to one row on the right by reference, amount tolerance, and date window. A result is classified as:

- `match` when reference, amount, and date all satisfy the pair rules;
- `amount_diff` when the reference and date match but the amount is outside tolerance;
- `timing_diff` when the reference and amount match but the date is outside the window; or
- `unmatched_left` / `unmatched_right` when no counterpart can be reconciled.

Optional matching passes include:

- `name_tokens_one_to_one`, using Jaccard similarity for rows without a reference match;
- `one_to_many`, for one aggregate row against several rows sharing a group key;
- `many_to_many`, for groups on both sides whose totals should be compared; and
- `subset_sum`, for a bounded subset of right-side rows whose amounts sum within tolerance; ambiguous answers are reported, never picked.

Grouped passes read their settlement unit from `group_by`: `reference`, `name`, `group_key`, `settlement_key` (a batch or payout column set with `settlement_col`, independent of duplicate detection), or `date` (value date). `subset_sum` accepts the same `group_by` to search one settlement unit at a time.

Duplicate detection is an annotation pass. It reports duplicate groups but does not discard rows or prevent them from participating in matching.

Read the [engine guide](docs/content/docs/cli/engine/index.md) before changing matching behavior.

## Results and output modes

`reconcile` supports these formats:

| Format | Memory profile | Use when |
|---|---|---|
| `json` | Buffers the full result | You need a conventional JSON object or deterministic output |
| `json-stream` | Releases Go objects early, but bytes accumulate | You need a streaming JSON object |
| `ndjson` | O(1) result memory | You need a crash-safe event stream or large-file output |
| `csv` | O(1) result memory | You need a flat tabular export |
| `table` | Buffers the full result | You need a human-readable terminal view |

For large jobs, prefer `ndjson` or `csv`:

~~~bash
reconify reconcile --config reconify.yaml --pair ledger_vs_psp \
  --format ndjson --out result.ndjson \
  --progress --progress-out progress.ndjson \
  --heartbeat-every 30s
~~~

Progress and diagnostics go to stderr. Reconciliation data goes to stdout or `--out`. `--progress-out` must be different from `--out`.

Use `--result-mode` to control emitted item events without changing the classification counters or monetary totals in the summary:

| Mode | Emits |
|---|---|
| `all` | Every event; default |
| `exceptions_only` | Diffs, unmatched rows, duplicates, and ambiguous groups; clean matches are suppressed |
| `summary_only` | Only the final summary |

For audits, `--audit` adds file hashes, timestamps, tool version, and the pair configuration snapshot. Combine it with `--audit-fixed-timestamp` when byte-identical reruns are required and the format supports audit data.

## Find duplicate payments

`reconify duplicates` scans one file for the same payment made twice, with no counterpart file:

~~~bash
reconify duplicates payments.csv --config reconify.yaml --source payments
reconify duplicates payments.csv --auto --format csv --out duplicates.csv
~~~

Two rules run, each when the source has the column it needs:

- `exact` groups rows sharing a non-empty key (`group_col`, else `ref_col`).
- `fuzzy` groups rows of the same sign whose amounts are within `--amount-tolerance-minor`, whose dates are within `--date-window` (default `3d`), and whose counterparty names (`name_col`) share at least `--name-threshold` of their words (default `0.6`). This finds the same payment typed under a different reference.

Each group reports the `rule`, a `score`, and the file, sheet, and row of every member, under `reconify.engine.duplicates.v1` (`reconify schema duplicates`). Output is deterministic, and each row is compared with at most `--max-candidates` others (default 50); `summary.candidate_limit_hits` reports when that limit skipped pairs. With `--auto` the date, amount, reference, and counterparty columns are inferred from the file; a column that is not confident only disables the rule that needs it. Finding duplicates exits `0`; add `--fail-if-duplicates` to exit `4`. The MCP tool is `find_duplicates`.

## Three-way match

`reconify three-way` runs the accounts payable three-way match: each supplier invoice line is checked against its purchase order line and the goods received for it.

~~~bash
reconify three-way --purchase-orders po_lines.csv --goods-receipts receipts.csv \
  --invoices invoice_lines.csv --price-tolerance-percent 2 --format table
~~~

Lines are joined by PO number and line number (or item code when a file has no line column). Columns with common names (`PO Number`, `Line`, `Qty Received`, `Unit Price`, `Invoice Number`, ...) are detected, or set them under `three_way` in `reconify.yaml`. Each line gets one status: `matched`, `price_variance`, `quantity_variance`, `not_received`, `not_ordered`, or `not_invoiced` (open). It carries the quantities, the price delta of each invoice line, amounts in minor units, and the file row of every input row. The report also totals each PO, each invoice, and each currency, under `reconify.engine.three-way.v1` (`reconify schema three-way`). Exceptions exit `0`; add `--fail-if-exceptions` to exit `4`. The MCP tool is `three_way_match`. See the [three-way match guide](docs/content/docs/cli/guides/three-way-match.mdx).

## Large files and resource limits

The right-side index can use one of four backends:

- `memory` for the fastest lookups and highest RAM use;
- `disk` for lower RAM use with SQLite temporary files;
- `auto` to choose based on file size and configured resource budgets; or
- `partitioned` for bounded-memory CSV reconciliation with disk-backed partitions.

Configure the backend and safety budgets under `index`:

~~~yaml
index:
  backend: auto
  spill_dir: /tmp/reconify
  max_memory_mb: 8192
  max_temp_disk_mb: 16384
  partition_count: 0
~~~

Budgets are safeguards, not throughput guarantees. Reconify reports the selected backend and its estimates in structured output. A run fails before completion if the selected strategy cannot satisfy its configured memory or temporary-disk budget.

### Input limits for untrusted files

When the input files come from someone you do not trust (for example uploads to a hosted service), bound what one file can cost before any reconciliation runs:

~~~yaml
limits:
  max_input_bytes: 104857600   # 100 MiB on disk, checked before parsing
  max_rows: 1000000            # data rows, excluding the header
  max_columns: 512             # header, CSV record, JSON object keys, XLSX row
  max_cell_bytes: 65536        # one CSV field, JSON value, XLSX cell, or statement text
  max_row_bytes: 1048576       # one CSV record, JSON row object, XLSX row, or statement entry
  xlsx:
    max_unzip_bytes: 536870912 # total uncompressed workbook size (zip bombs)
    max_xml_bytes: 16777216    # largest worksheet held in memory; larger ones spill to a temp file
    max_sheets: 32
~~~

Each limit has a matching flag (`--max-input-bytes`, `--max-rows`, `--max-columns`, `--max-cell-bytes`, `--max-row-bytes`, `--xlsx-max-unzip-bytes`, `--xlsx-max-xml-bytes`, `--xlsx-max-sheets`) on `inspect`, `cells`, `parse`, `config infer`, `config check-source`, `reconcile`, and `verify`. A flag overrides the config, and an explicit `0` disables a limit.

Without `--agent`, unset limits are unbounded, so existing runs behave exactly as before. Under `--agent`, these defaults apply unless the config or a flag sets the limit: `max_columns: 16384`, `max_cell_bytes: 1048576` (1 MiB), `max_row_bytes: 16777216` (16 MiB), `xlsx.max_unzip_bytes: 2147483648` (2 GiB), and `xlsx.max_sheets: 1024`. File size and row count have no agent default, because large streaming inputs are a supported use case. `reconify capabilities` lists every limit with its flag and agent default.

CSV and JSON limits are enforced while bytes are read, so one oversized field or record is rejected before it is held in memory. XLSX archives are checked from the zip directory before excelize inflates anything. A breach stops the command with exit code `2` and the `INPUT_LIMIT_EXCEEDED` diagnostic, whose `details` carry `limit`, `value` (the first observed value above the maximum), `max`, `source` (the source name, or the file path when no source mapping applies), `file`, and `row` when the breach is tied to a row.

Read the [performance guide](docs/content/docs/cli/performance/index.md) before changing streaming, indexing, or large-file behavior. Read [partitioned parallelism](docs/architecture/partitioned-parallelism.md) before changing partition workers, result chunks, carry-forward, or queue behavior.

## Automation contract

Use `--agent` for machine-readable defaults and `--error-format json` for structured diagnostics on stderr:

~~~bash
reconify reconcile --agent --error-format json \
  --config reconify.yaml --pair ledger_vs_psp \
  --format ndjson --out result.ndjson
~~~

Exit codes are stable for scripts and CI:

| Code | Meaning |
|---:|---|
| `0` | Command succeeded |
| `1` | Unexpected or internal error |
| `2` | Configuration, validation, usage, or verification error (unknown command or flag, wrong argument count, invalid flag value, failing `reconify verify` check); the diagnostic code distinguishes them |
| `3` | Reconciliation completed with unmatched rows when `--fail-if-unmatched` is set |
| `4` | Reconciliation completed with exception events when `--fail-if-exceptions` is set; takes precedence over `3`. `reconify duplicates` also exits `4` when `--fail-if-duplicates` is set and duplicate groups were found, and `reconify three-way` when `--fail-if-exceptions` is set and any line is an exception |

Usage errors previously exited `1` as `INTERNAL_ERROR`. They now exit `2` with diagnostic code `USAGE_ERROR`, `details.usage`, and, when a close match exists, `details.did_you_mean`.

Config validation failures carry every problem as `details.errors`, an array of `{"path", "message"}` objects. Under `--agent` or `--error-format json` the JSON envelope is the only stderr output.

When the config defines exactly one pair, `reconcile` and `verify` default `--pair` to it. With several pairs, pass `--pair`; without it the `CONFIG_INVALID` diagnostic lists the names in `details.pairs`.

`reconify config infer LEFT RIGHT` accepts the two input files positionally, equivalent to `--left` and `--right`.

### Verify the deliverables

`reconify verify` checks the three files an agent workflow produces and prints a `reconify.engine.verification.v1` checklist:

~~~bash
reconify --agent verify --config reconify.yaml --result result.json --explanation explanation.json
~~~

It confirms that the config validates, that each source's `file_pattern` still resolves and matches its file, that a fresh run reproduces the summary counters in `result.json` (whatever `--format` or `--result-mode` wrote it), and that `explanation.json` equals `reconify explain result.json`. A missing `result.json` or `explanation.json` is skipped unless `--result` or `--explanation` names it. The checklist is JSON under `--agent` or when stdout is not a terminal, and a text checklist on a terminal (`--format json|text` overrides).

To record every invocation, set `RECONIFY_TRACE_FILE=/path/trace.jsonl`; each `reconify` process then appends one JSON line with `argv`, `exit_code`, `duration_ms`, and `diagnostic_code`.

The versioned schemas are available through `reconify schema capabilities`, `reconify schema result`, `reconify schema diagnostic`, `reconify schema profile`, `reconify schema explanation`, `reconify schema verification`, `reconify schema duplicates`, `reconify schema three-way`, `reconify schema cells`, and `reconify config schema`.

## Go library

The `config` and `engine` packages can be imported by other Go modules:

~~~go
package main

import (
	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine"
)

func reconcile() error {
	cfg, err := config.Load("reconify.yaml")
	if err != nil {
		return err
	}

	left, err := engine.Parse("ledger", "ledger.csv", cfg.Sources["ledger"].Parser)
	if err != nil {
		return err
	}
	right, err := engine.Parse("psp", "psp.csv", cfg.Sources["psp"].Parser)
	if err != nil {
		return err
	}

	_, err = engine.Reconcile("ledger_vs_psp", "ledger", "psp", left, right, cfg.Pairs["ledger_vs_psp"])
	return err
}
~~~

For large inputs, prefer the CLI streaming path or the engine streaming APIs documented in the engine package.

## Development

Prerequisite: Go 1.26.0 or newer. CI, release binaries, and the container image are built with the toolchain pinned by the `toolchain` line in `go.mod` (currently go1.27.5); with the default `GOTOOLCHAIN=auto`, an older Go downloads it automatically. When bumping it, update the `golang` builder image in `Dockerfile.cli` too; CI fails when they differ.

~~~bash
go mod download
go run ./cmd/reconify --help
go test ./...
make build
~~~

Before opening a pull request after a code change, run the repository quality gate:

~~~bash
make check
~~~

`make check` covers module drift, formatting, dependency boundaries, linting, security scans, race-tested coverage, builds, and smoke benchmarks. `make preflight` is an alias.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the pull request process. The documentation site lives under [docs/](docs/), and the installable agent workflows are packaged under [skills/](skills/).

## License

Reconify is released under the [MIT License](LICENSE).
