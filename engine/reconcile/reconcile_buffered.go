//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package reconcile

import (
	"context"
	"fmt"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/matching"
	engineTelemetry "github.com/reconifyhq/reconify/engine/telemetry"
)

func reconcileBuffered(ctx context.Context, pair config.Pair, firstPass int, left, right []Transaction, windowDays, maxBuffer int,
	leftSource, rightSource string, w ResultWriter, reporter *engineTelemetry.Reporter,
) (Summary, error) {
	leftCount, rightCount := len(left), len(right)
	bufferSize := leftCount + rightCount
	if maxBuffer > 0 && bufferSize > maxBuffer {
		observeWarning(w, reporter, Warning{Code: WarningTokenBufferPressure,
			Message: fmt.Sprintf("unmatched buffer is %d rows (limit %d); memory usage may be high", bufferSize, maxBuffer)})
	}
	result := &Result{}
	tolerance := pair.AmountToleranceMinor
	threshold := matching.ResolveNameMatchThreshold(pair.NameMatchThreshold)
	passes := matching.EffectivePasses(pair)[firstPass:]
	for i, pass := range passes {
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		stage := pass.Type
		if stage == config.PassTypeNameTokensOneToOne {
			stage = "token_match"
		}
		rows := len(left) + len(right)
		reporter.Start(stage, leftSource, rightSource, nil)
		reporter.Progress(rows)
		events := &Result{}
		switch pass.Type {
		case config.PassTypeNameTokensOneToOne:
			left, right = matching.MatchByNameTokens(events, left, right, tolerance, windowDays, threshold)
		case config.PassTypeAmountDateOneToOne:
			left, right = matching.MatchByAmountDate(events, left, right, tolerance, windowDays)
		case config.PassTypeSubsetSum:
			left, right = matching.MatchBySubsetSum(events, left, right, tolerance, windowDays, pass)
		}
		matching.NewPassContext(pair, firstPass+i, tolerance, windowDays).AnnotateSince(events, matching.ResultMark{})
		result.Matched = append(result.Matched, events.Matched...)
		result.AmbiguousGroups = append(result.AmbiguousGroups, events.AmbiguousGroups...)
		result.SubsetSumMatched = append(result.SubsetSumMatched, events.SubsetSumMatched...)
		result.SubsetSumAmbiguous = append(result.SubsetSumAmbiguous, events.SubsetSumAmbiguous...)
		result.SubsetSumSkipped = append(result.SubsetSumSkipped, events.SubsetSumSkipped...)
		if err := WriteResultEvents(w, events, true); err != nil {
			return Summary{}, err
		}
		if i == len(passes)-1 {
			remaining := &Result{UnmatchedLeft: left, UnmatchedRight: right}
			if err := WriteResultEvents(w, remaining, true); err != nil {
				return Summary{}, err
			}
		}
		reporter.Complete(rows)
	}
	result.UnmatchedLeft, result.UnmatchedRight = left, right
	return buildSummary(leftCount, rightCount, result, "")
}
