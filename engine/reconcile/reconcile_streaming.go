//nolint:revive // This package preserves stable compatibility names.
//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package reconcile

import (
	"context"
	"fmt"

	//nolint:staticcheck // Domain types are deliberately imported into the implementation namespace.
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/matching"

	"math"
	"time"

	"github.com/reconifyhq/reconify/config"
	engineTelemetry "github.com/reconifyhq/reconify/engine/telemetry"
)

// ReconcileStreaming reconciles two configured input files through a caller-owned
// right-side index while emitting result events to w.
func ReconcileStreaming(
	ctx context.Context,
	pairName string,
	leftSource string,
	rightSource string,
	leftPath string,
	rightPath string,
	leftCfg config.ParserCfg,
	rightCfg config.ParserCfg,
	pair config.Pair,
	idx RightIndex,
	w ResultWriter,
	maxTokenBuffer int,
) error {
	return reconcileStreaming(ctx, pairName, leftSource, rightSource, leftPath, rightPath, leftCfg, rightCfg, pair, idx, w, maxTokenBuffer, nil)
}

// ReconcileStreamingWithProgress is identical to ReconcileStreaming, but emits progress
// updates every progressEvery rows when progress != nil. If progressEvery <= 0,
// it defaults to 1,000,000 rows.
func ReconcileStreamingWithProgress(
	ctx context.Context,
	pairName string,
	leftSource string,
	rightSource string,
	leftPath string,
	rightPath string,
	leftCfg config.ParserCfg,
	rightCfg config.ParserCfg,
	pair config.Pair,
	idx RightIndex,
	w ResultWriter,
	maxTokenBuffer int,
	progress ProgressFunc,
	progressEvery int,
) error {
	reporter := engineTelemetry.NewReporter(TelemetryOptions{
		ProgressEvery: progressEvery,
		Sink:          legacyProgressSink(progress),
	})
	defer reporter.Close()
	return reconcileStreaming(ctx, pairName, leftSource, rightSource, leftPath, rightPath, leftCfg, rightCfg, pair, idx, w, maxTokenBuffer, reporter)
}

// ReconcileStreamingWithTelemetry emits typed lifecycle telemetry while preserving
// the streaming reconciliation and ResultWriter behavior of ReconcileStreaming.
func ReconcileStreamingWithTelemetry(
	ctx context.Context,
	pairName string,
	leftSource string,
	rightSource string,
	leftPath string,
	rightPath string,
	leftCfg config.ParserCfg,
	rightCfg config.ParserCfg,
	pair config.Pair,
	idx RightIndex,
	w ResultWriter,
	maxTokenBuffer int,
	telemetry TelemetryOptions,
) error {
	reporter := engineTelemetry.NewReporter(telemetry)
	if reporter != nil {
		defer reporter.Close()
	}
	err := reconcileStreaming(ctx, pairName, leftSource, rightSource, leftPath, rightPath, leftCfg, rightCfg, pair, idx, w, maxTokenBuffer, reporter)
	if err != nil {
		reporter.Fail(0)
	}
	return err
}

func legacyProgressSink(progress ProgressFunc) TelemetrySink {
	if progress == nil {
		return nil
	}
	return func(event TelemetryEvent) error {
		if event.Type != "progress" || (event.Status != "running" && event.Status != "completed") {
			return nil
		}
		if event.Stage != "right_index" && event.Stage != "left_match" {
			return nil
		}
		progress(ProgressEvent{
			Phase:   event.Stage,
			Rows:    event.Rows,
			Elapsed: time.Duration(event.Elapsed * float64(time.Second)),
			Done:    event.Status == "completed",
		})
		return nil
	}
}

type streamingDuplicateOptions struct {
	rightRepresentativeRows    map[int]struct{}
	leftRepresentativeRows     map[int]struct{}
	rightPartitionOriginalRows []partitionRow
	leftPartitionOriginalRows  []partitionRow
	// rightPartitionInput and leftPartitionInput are the original files the
	// partitions were staged from.
	rightPartitionInput string
	leftPartitionInput  string
	// partition marks a run over one partition of the inputs. Warnings that
	// count rows are then left to the partitioned backend, which has seen
	// every row.
	partition bool
}

func partitionOriginalRow(originalRows []partitionRow, rowNum int) int {
	if rowNum > 0 && rowNum <= len(originalRows) {
		return originalRows[rowNum-1].Row
	}
	return rowNum
}

func reconcileStreaming(
	ctx context.Context,
	pairName string,
	leftSource string,
	rightSource string,
	leftPath string,
	rightPath string,
	leftCfg config.ParserCfg,
	rightCfg config.ParserCfg,
	pair config.Pair,
	idx RightIndex,
	w ResultWriter,
	maxTokenBuffer int,
	reporter *engineTelemetry.Reporter,
) error {
	return reconcileStreamingWithOptions(ctx, pairName, leftSource, rightSource, leftPath, rightPath, leftCfg, rightCfg, pair, idx, w, maxTokenBuffer, reporter, streamingDuplicateOptions{})
}

func reconcileStreamingWithOptions(
	ctx context.Context,
	pairName string,
	leftSource string,
	rightSource string,
	leftPath string,
	rightPath string,
	leftCfg config.ParserCfg,
	rightCfg config.ParserCfg,
	pair config.Pair,
	idx RightIndex,
	w ResultWriter,
	maxTokenBuffer int,
	reporter *engineTelemetry.Reporter,
	duplicateOptions streamingDuplicateOptions,
) error {
	if err := validateStreamingCollaborators(idx, w); err != nil {
		return err
	}
	dateWindowDays, err := matching.ParseDateWindow(pair.DateWindow)
	if err != nil {
		return fmt.Errorf("invalid date_window: %w", err)
	}

	tolerance := pair.AmountToleranceMinor
	cc := matching.CurrencyTracker{}
	referencePass := matching.PassContextFor(pair, config.PassTypeReferenceOneToOne, tolerance, dateWindowDays)
	passes := matching.EffectivePasses(pair)
	if err := validateStreamingPassOrder(passes); err != nil {
		return err
	}
	runReference := passes[0].Type == config.PassTypeReferenceOneToOne
	bufferedStart := 0
	if runReference {
		bufferedStart = 1
	}
	bufferUnmatched := len(passes) > bufferedStart
	// -----------------------------------------------------------------------
	// Pass 1: stream right CSV into index, track right duplicates
	// -----------------------------------------------------------------------
	// Force SkipRaw for the right side — Raw data in the index wastes memory.
	rightCfgNoRaw := rightCfg
	rightCfgNoRaw.SkipRaw = true

	rightPolicy := rightCfg.ResolvedDuplicatePolicy()
	financialMatchCount, financialDiffCount, financialUncheckedCount := 0, 0, 0
	settlementMatchCount, settlementDiffCount := 0, 0
	emitFinancial := func(tx Transaction) error {
		fw, ok := w.(FinancialEventWriter)
		if !ok {
			return nil
		}
		for _, check := range tx.FinancialChecks {
			finding := FinancialEffectFinding{Transaction: tx, Check: check}
			var err error
			if check.Field == "settlement" {
				switch check.Status {
				case "match":
					settlementMatchCount++
					err = fw.WriteSettlementMatch(finding)
				case "diff":
					settlementDiffCount++
					err = fw.WriteSettlementDiff(finding)
				}
				if err != nil {
					return err
				}
				continue
			}
			switch check.Status {
			case "match":
				financialMatchCount++
				err = fw.WriteFinancialEffectMatch(finding)
			case "diff":
				financialDiffCount++
				err = fw.WriteFinancialEffectDiff(finding)
			case "unchecked":
				financialUncheckedCount++
				err = fw.WriteFinancialUnchecked(finding)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	// rightSeen/rightDupKeys are only used for the "flag" policy.
	rightSeen := make(map[string]uint8)
	rightDupKeys := make(map[string]bool)
	// rightMergeSeen deduplicates for "merge" (first-seen wins).
	rightMergeSeen := make(map[string]bool)
	// rightLatestBuf accumulates last-seen rows per GroupKey for "latest".
	var rightLatestBuf *latestBuffer
	if rightPolicy == config.DuplicatePolicyLatest {
		rightLatestBuf = newLatestBuffer()
	}
	var totalRight int
	reporter.Start("right_index", rightSource, rightSource, nil)

	if err := ParseEach(ctx, rightSource, rightPath, rightCfgNoRaw, func(tx Transaction, rowNum int) error {
		totalRight++
		restorePartitionTransaction(&tx, rightSource, duplicateOptions.rightPartitionInput, duplicateOptions.rightPartitionOriginalRows, rowNum)
		if err := cc.Observe(rightSource, tx); err != nil {
			return err
		}
		reporter.Progress(totalRight)
		if duplicateOptions.rightRepresentativeRows != nil && tx.GroupKey != "" {
			if _, ok := duplicateOptions.rightRepresentativeRows[partitionOriginalRow(duplicateOptions.rightPartitionOriginalRows, rowNum)]; !ok {
				return nil
			}
		}
		switch rightPolicy {
		case config.DuplicatePolicyFlag:
			if tx.GroupKey != "" {
				if rightSeen[tx.GroupKey] < 2 {
					rightSeen[tx.GroupKey]++
				}
				if rightSeen[tx.GroupKey] == 2 {
					rightDupKeys[tx.GroupKey] = true
				}
			}
			if err := emitFinancial(tx); err != nil {
				return err
			}
			return idx.Add(tx)
		case config.DuplicatePolicyKeep:
			if err := emitFinancial(tx); err != nil {
				return err
			}
			return idx.Add(tx)
		case config.DuplicatePolicyMerge:
			if tx.GroupKey != "" && rightMergeSeen[tx.GroupKey] {
				return nil // skip duplicate; first-seen already in index
			}
			if tx.GroupKey != "" {
				rightMergeSeen[tx.GroupKey] = true
			}
			if err := emitFinancial(tx); err != nil {
				return err
			}
			return idx.Add(tx)
		case config.DuplicatePolicyLatest:
			if tx.GroupKey != "" {
				rightLatestBuf.put(tx.GroupKey, tx) // overwrite with latest row
				return nil
			}
			if err := emitFinancial(tx); err != nil {
				return err
			}
			return idx.Add(tx)
		}
		if err := emitFinancial(tx); err != nil {
			return err
		}
		return idx.Add(tx)
	}); err != nil {
		return fmt.Errorf("parse right source: %w", err)
	}
	// For "latest": bulk-add the last-seen row per GroupKey after the full scan.
	if rightPolicy == config.DuplicatePolicyLatest {
		if err := rightLatestBuf.each(func(tx Transaction) error {
			if err := emitFinancial(tx); err != nil {
				return err
			}
			return idx.Add(tx)
		}); err != nil {
			return err
		}
	}
	reporter.Complete(totalRight)

	// Emit right duplicate groups via targeted re-scan (flag policy only).
	// matching.CollectDuplicates is only called when duplicates actually exist.
	dupTxnCount := 0
	if rightPolicy == config.DuplicatePolicyFlag && len(rightDupKeys) > 0 {
		reporter.Start("right_duplicate_scan", rightSource, rightSource, nil)
		groups, err := matching.CollectDuplicates(ctx, rightSource, rightPath, rightCfg, rightDupKeys)
		if err != nil {
			return fmt.Errorf("collect right duplicates: %w", err)
		}
		for _, g := range groups {
			dupTxnCount += len(g.Transactions)
			reporter.Progress(dupTxnCount)
			if err := w.WriteDuplicate(g); err != nil {
				return err
			}
		}
		reporter.Complete(dupTxnCount)
	}

	// -----------------------------------------------------------------------
	// Pass 2: stream left CSV, match against index, emit events immediately
	// -----------------------------------------------------------------------
	reporter.Start("left_match", leftSource, rightSource, nil)
	leftPolicy := leftCfg.ResolvedDuplicatePolicy()
	// leftSeen/leftDupKeys are only used for the "flag" policy.
	leftSeen := make(map[string]uint8)
	leftDupKeys := make(map[string]bool)
	// leftMergeSeen deduplicates for "merge" (first-seen wins).
	leftMergeSeen := make(map[string]bool)
	// leftLatestBuf accumulates last-seen rows per GroupKey for "latest".
	var leftLatestBuf *latestBuffer
	if leftPolicy == config.DuplicatePolicyLatest {
		leftLatestBuf = newLatestBuffer()
	}

	var (
		matchedCount       int
		amountDiffCount    int
		timingDiffCount    int
		unmatchedLeftCount int
		bufferedLeft       []Transaction

		// Monetary accumulators (minor units). Always populated; negligible cost.
		matchedAmtLeft    int64
		matchedAmtRight   int64
		unmatchedAmtLeft  int64
		unmatchedAmtRight int64
		amountDiffTotal   int64
	)
	var totalLeft int

	recordUnmatchedLeft := func(tx Transaction) error {
		if bufferUnmatched {
			bufferedLeft = append(bufferedLeft, tx)
			return nil
		}
		unmatchedLeftCount++
		unmatchedAmtLeft += tx.Amount
		return w.WriteUnmatched(tx, "left")
	}

	// doMatchLeft executes the core match logic for one left transaction.
	// Extracted so it can be called both from the ParseEach callback and from
	// the post-scan loop used by the "latest" policy.
	doMatchLeft := func(ltx Transaction) error {
		if !runReference || ltx.Reference == "" {
			return recordUnmatchedLeft(ltx)
		}
		decision, err := decideMatch(ltx, idx, tolerance, dateWindowDays)
		if err != nil {
			return err
		}
		switch decision.outcome {
		case outcomeExact:
			if err := idx.MarkUsed(decision.right); err != nil {
				return fmt.Errorf("mark used: %w", err)
			}
			matchedCount++
			matchedAmtLeft += ltx.Amount
			matchedAmtRight += decision.rightTx.Amount
			return w.WriteMatch(MatchedPair{Left: ltx, Right: decision.rightTx, Match: referencePass.OneToOne(ltx, decision.rightTx)})
		case outcomeAmountDiff:
			if err := idx.MarkUsed(decision.right); err != nil {
				return fmt.Errorf("mark used: %w", err)
			}
			amountDiffCount++
			diff := decision.amountDiffMinor
			if diff < 0 {
				amountDiffTotal += -diff
			} else {
				amountDiffTotal += diff
			}
			return w.WriteAmountDiff(AmountDiffPair{
				Left:      ltx,
				Right:     decision.rightTx,
				DiffMinor: decision.amountDiffMinor,
				Match:     referencePass.OneToOne(ltx, decision.rightTx),
			})
		case outcomeTimingDiff:
			if err := idx.MarkUsed(decision.right); err != nil {
				return fmt.Errorf("mark used: %w", err)
			}
			timingDiffCount++
			return w.WriteTimingDiff(TimingDiffPair{
				Left:     ltx,
				Right:    decision.rightTx,
				DaysDiff: decision.daysDiff,
				Match:    referencePass.OneToOne(ltx, decision.rightTx),
			})
		}
		return recordUnmatchedLeft(ltx)
	}

	if err := ParseEach(ctx, leftSource, leftPath, leftCfg, func(ltx Transaction, rowNum int) error {
		totalLeft++
		restorePartitionTransaction(&ltx, leftSource, duplicateOptions.leftPartitionInput, duplicateOptions.leftPartitionOriginalRows, rowNum)
		if err := cc.Observe(leftSource, ltx); err != nil {
			return err
		}
		reporter.Progress(totalLeft)
		if duplicateOptions.leftRepresentativeRows != nil && ltx.GroupKey != "" {
			if _, ok := duplicateOptions.leftRepresentativeRows[partitionOriginalRow(duplicateOptions.leftPartitionOriginalRows, rowNum)]; !ok {
				return nil
			}
		}
		switch leftPolicy {
		case config.DuplicatePolicyFlag:
			if ltx.GroupKey != "" {
				if leftSeen[ltx.GroupKey] < 2 {
					leftSeen[ltx.GroupKey]++
				}
				if leftSeen[ltx.GroupKey] == 2 {
					leftDupKeys[ltx.GroupKey] = true
				}
			}
			if err := emitFinancial(ltx); err != nil {
				return err
			}
			return doMatchLeft(ltx)
		case config.DuplicatePolicyKeep:
			if err := emitFinancial(ltx); err != nil {
				return err
			}
			return doMatchLeft(ltx)
		case config.DuplicatePolicyMerge:
			if ltx.GroupKey != "" && leftMergeSeen[ltx.GroupKey] {
				return nil // skip duplicate; already counted in totalLeft
			}
			if ltx.GroupKey != "" {
				leftMergeSeen[ltx.GroupKey] = true
			}
			if err := emitFinancial(ltx); err != nil {
				return err
			}
			return doMatchLeft(ltx)
		case config.DuplicatePolicyLatest:
			if ltx.GroupKey != "" {
				leftLatestBuf.put(ltx.GroupKey, ltx) // overwrite with latest row
				return nil
			}
			if err := emitFinancial(ltx); err != nil {
				return err
			}
			return doMatchLeft(ltx)
		}
		if err := emitFinancial(ltx); err != nil {
			return err
		}
		return doMatchLeft(ltx)
	}); err != nil {
		return fmt.Errorf("parse left source: %w", err)
	}
	// For "latest": process buffered left rows after the full scan completes.
	if leftPolicy == config.DuplicatePolicyLatest {
		if err := leftLatestBuf.each(func(ltx Transaction) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := emitFinancial(ltx); err != nil {
				return err
			}
			return doMatchLeft(ltx)
		}); err != nil {
			return err
		}
	}
	reporter.Complete(totalLeft)

	// Emit left duplicate groups via targeted re-scan (flag policy only).
	if leftPolicy == config.DuplicatePolicyFlag && len(leftDupKeys) > 0 {
		reporter.Start("left_duplicate_scan", leftSource, rightSource, nil)
		groups, err := matching.CollectDuplicates(ctx, leftSource, leftPath, leftCfg, leftDupKeys)
		if err != nil {
			return fmt.Errorf("collect left duplicates: %w", err)
		}
		for _, g := range groups {
			dupTxnCount += len(g.Transactions)
			reporter.Progress(dupTxnCount)
			if err := w.WriteDuplicate(g); err != nil {
				return err
			}
		}
		reporter.Complete(dupTxnCount)
	}

	// -----------------------------------------------------------------------
	// After pass 2: collect unused right-side transactions
	// -----------------------------------------------------------------------
	var bufferedRight []Transaction
	unmatchedRightCount := 0

	if err := idx.IterateUnused(func(tx Transaction) error {
		if bufferUnmatched {
			bufferedRight = append(bufferedRight, tx)
			return nil
		}
		unmatchedRightCount++
		unmatchedAmtRight += tx.Amount
		return w.WriteUnmatched(tx, "right")
	}); err != nil {
		return err
	}
	var buffered Summary
	totalDiscrepancy := unmatchedAmtLeft + unmatchedAmtRight
	if bufferUnmatched {
		buffered, err = reconcileBuffered(ctx, pair, bufferedStart, bufferedLeft, bufferedRight, dateWindowDays,
			maxTokenBuffer, leftSource, rightSource, w, reporter)
		if err != nil {
			return err
		}
		matchedCount += buffered.MatchedCount
		matchedAmtLeft += buffered.MatchedAmountLeft
		matchedAmtRight += buffered.MatchedAmountRight
		unmatchedLeftCount = buffered.UnmatchedLeft
		unmatchedRightCount = buffered.UnmatchedRight
		unmatchedAmtLeft = buffered.UnmatchedAmountLeft
		unmatchedAmtRight = buffered.UnmatchedAmountRight
		totalDiscrepancy = buffered.TotalDiscrepancy
	}

	// -----------------------------------------------------------------------
	// Summary
	// -----------------------------------------------------------------------
	total := totalLeft
	if totalRight > total {
		total = totalRight
	}
	matchRate := 0.0
	if total > 0 {
		matchRate = math.Round(float64(matchedCount)/float64(total)*10000) / 100
	}
	reconciledCount := matchedCount + amountDiffCount + timingDiffCount + buffered.SubsetSumMatchedCount
	reconciledRate := 0.0
	if total > 0 {
		reconciledRate = math.Round(float64(reconciledCount)/float64(total)*10000) / 100
	}

	if !duplicateOptions.partition {
		for _, warning := range cc.Warnings() {
			observeWarning(w, reporter, Warning{Code: WarningEmptyCurrency, Message: warning})
		}
	}

	reporter.Start("finalization", leftSource, rightSource, nil)
	reporter.Progress(totalLeft + totalRight)
	if err := w.WriteSummary(Summary{
		Currency:                  cc.Currency(),
		TotalLeft:                 totalLeft,
		TotalRight:                totalRight,
		MatchedCount:              matchedCount,
		UnmatchedLeft:             unmatchedLeftCount,
		UnmatchedRight:            unmatchedRightCount,
		AmountDiffCount:           amountDiffCount,
		TimingDiffCount:           timingDiffCount,
		DuplicateCount:            dupTxnCount,
		MatchRatePct:              matchRate,
		ReconciledRatePct:         reconciledRate,
		SubsetSumMatchedCount:     buffered.SubsetSumMatchedCount,
		SubsetSumAmbiguousCount:   buffered.SubsetSumAmbiguousCount,
		SubsetSumSkippedCount:     buffered.SubsetSumSkippedCount,
		FinancialEffectMatchCount: financialMatchCount,
		FinancialEffectDiffCount:  financialDiffCount,
		FinancialUncheckedCount:   financialUncheckedCount,
		SettlementMatchCount:      settlementMatchCount,
		SettlementDiffCount:       settlementDiffCount,
		MatchedAmountLeft:         matchedAmtLeft,
		MatchedAmountRight:        matchedAmtRight,
		UnmatchedAmountLeft:       unmatchedAmtLeft,
		UnmatchedAmountRight:      unmatchedAmtRight,
		AmountDiffTotal:           amountDiffTotal,
		AmbiguousGroupCount:       buffered.AmbiguousGroupCount,
		AmbiguousAmountLeft:       buffered.AmbiguousAmountLeft,
		AmbiguousAmountRight:      buffered.AmbiguousAmountRight,
		TotalDiscrepancy:          totalDiscrepancy + amountDiffTotal,
	}); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	reporter.Complete(totalLeft + totalRight)
	return nil
}

// restorePartitionTransaction gives a row parsed from a partition spill file
// the ID and location of its original input row.
func restorePartitionTransaction(tx *Transaction, source, input string, originalRows []partitionRow, rowNum int) {
	if rowNum <= 0 || rowNum > len(originalRows) {
		return
	}
	originalRows[rowNum-1].restore(tx, source, input)
}

// containsPass returns true if passes contains a pass of the given type.
func containsPass(passes []config.PassConfig, passType string) bool {
	for _, p := range passes {
		if p.Type == passType {
			return true
		}
	}
	return false
}

// The reference pass runs during the left scan. Other supported passes
// run on the buffered rows in the configured order.
func validateStreamingPassOrder(passes []config.PassConfig) error {
	for i, p := range passes {
		switch p.Type {
		case config.PassTypeReferenceOneToOne:
			if i != 0 {
				return fmt.Errorf("streaming: %s at passes[%d] must be first; move it to the start or omit it", p.Type, i)
			}
		case config.PassTypeNameTokensOneToOne, config.PassTypeAmountDateOneToOne, config.PassTypeSubsetSum:
		default:
			return fmt.Errorf("streaming: unsupported pass type %q at passes[%d]", p.Type, i)
		}
	}
	return nil
}
