package domain

import (
	"sort"
	"time"
)

// MetricSample represents a minimal projection of a usage_log row for overview aggregation.
type MetricSample struct {
	ChannelID        uint64
	ProviderType     string
	StatusCode       int
	PromptTokens     int
	CompletionTokens int
	CostQuota        int64
	TTFTMs           int
	CreatedAt        time.Time
}

type bucketAccumulator struct {
	sortKey  int64
	label    string
	requests int64
	tokens   int64
	ttfts    []int
	ttftSum  int64
}

// ComputeMetricsOverview aggregates totals, latency percentiles, time-series buckets,
// and per-channel distribution from raw usage samples.
func ComputeMetricsOverview(samples []MetricSample, since time.Time) *MetricsOverview {
	ov := &MetricsOverview{
		TimeSeries:          []TimeSeriesPoint{},
		ChannelDistribution: []ChannelShare{},
	}
	if len(samples) == 0 {
		return ov
	}

	minuteBuckets := !since.IsZero() && time.Since(since) <= 2*time.Hour
	bucketMap := make(map[string]*bucketAccumulator)
	chMap := make(map[uint64]*ChannelShare)

	var allTTFTs []int
	var allTTFTSum int64

	for _, s := range samples {
		if !since.IsZero() && s.CreatedAt.Before(since) {
			continue
		}
		ov.TotalRequests++
		if s.StatusCode >= 200 && s.StatusCode < 400 {
			ov.SuccessRequests++
		}
		ov.TotalPromptTokens += int64(s.PromptTokens)
		ov.TotalCompletionTokens += int64(s.CompletionTokens)
		ov.TotalCostQuota += s.CostQuota
		if s.TTFTMs > 0 {
			allTTFTs = append(allTTFTs, s.TTFTMs)
			allTTFTSum += int64(s.TTFTMs)
		}

		ts := s.CreatedAt.Local()
		var label string
		var sortKey int64
		if minuteBuckets {
			aligned := ts.Truncate(time.Minute)
			label = aligned.Format("15:04")
			sortKey = aligned.Unix()
		} else {
			aligned := ts.Truncate(time.Hour)
			label = aligned.Format("01-02 15:00")
			sortKey = aligned.Unix()
		}

		acc, ok := bucketMap[label]
		if !ok {
			acc = &bucketAccumulator{sortKey: sortKey, label: label}
			bucketMap[label] = acc
		}
		acc.requests++
		acc.tokens += int64(s.PromptTokens + s.CompletionTokens)
		if s.TTFTMs > 0 {
			acc.ttfts = append(acc.ttfts, s.TTFTMs)
			acc.ttftSum += int64(s.TTFTMs)
		}

		if s.ChannelID > 0 {
			share, ok := chMap[s.ChannelID]
			if !ok {
				share = &ChannelShare{
					ChannelID:    s.ChannelID,
					ProviderType: s.ProviderType,
				}
				chMap[s.ChannelID] = share
			}
			share.Requests++
			share.Tokens += int64(s.PromptTokens + s.CompletionTokens)
		}
	}

	if len(allTTFTs) > 0 {
		sort.Ints(allTTFTs)
		ov.AvgTTFTMs = float64(allTTFTSum) / float64(len(allTTFTs))
		ov.P50TTFTMs = PercentileSorted(allTTFTs, 0.50)
		ov.P95TTFTMs = PercentileSorted(allTTFTs, 0.95)
		ov.P99TTFTMs = PercentileSorted(allTTFTs, 0.99)
	}

	buckets := make([]*bucketAccumulator, 0, len(bucketMap))
	for _, b := range bucketMap {
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].sortKey < buckets[j].sortKey })

	for _, b := range buckets {
		pt := TimeSeriesPoint{
			Bucket:   b.label,
			Requests: b.requests,
			Tokens:   b.tokens,
		}
		if len(b.ttfts) > 0 {
			sort.Ints(b.ttfts)
			pt.AvgTTFTMs = float64(b.ttftSum) / float64(len(b.ttfts))
			pt.P95TTFTMs = PercentileSorted(b.ttfts, 0.95)
		}
		ov.TimeSeries = append(ov.TimeSeries, pt)
	}

	shares := make([]ChannelShare, 0, len(chMap))
	for _, sh := range chMap {
		shares = append(shares, *sh)
	}
	sort.Slice(shares, func(i, j int) bool {
		if shares[i].Requests != shares[j].Requests {
			return shares[i].Requests > shares[j].Requests
		}
		return shares[i].ChannelID < shares[j].ChannelID
	})
	ov.ChannelDistribution = shares
	return ov
}

// PercentileSorted returns the value at percentile p in [0,1] from an ascending slice.
func PercentileSorted(sorted []int, p float64) int {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
