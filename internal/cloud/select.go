package cloud

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var StockOrder = map[string]int{
	"EnoughStock": 0,
	"NormalStock": 1,
	"UnderStock":  2,
}

func QueryRegions[Item any](ctx context.Context, regions []string, query func(context.Context, string) ([]Item, error)) ([][]Item, []error) {
	perRegion := make([][]Item, len(regions))
	errorsByIndex := make([]error, len(regions))
	if ctx.Err() != nil {
		return perRegion, errorsByIndex
	}
	if len(regions) == 1 {
		perRegion[0], errorsByIndex[0] = query(ctx, regions[0])
		return perRegion, errorsByIndex
	}
	jobs := make(chan int, len(regions))
	for index := range regions {
		jobs <- index
	}
	close(jobs)
	var group sync.WaitGroup
	for range min(8, len(regions)) {
		group.Go(func() {
			for index := range jobs {
				if ctx.Err() != nil {
					return
				}
				perRegion[index], errorsByIndex[index] = query(ctx, regions[index])
			}
		})
	}
	group.Wait()
	return perRegion, errorsByIndex
}

func ScanAll(ctx context.Context, regions []string, scan func(context.Context, string) ([]Candidate, error)) (ScanResult, error) {
	result := ScanResult{}
	if len(regions) == 0 {
		return result, fmt.Errorf("没有可扫描的地域")
	}
	perRegion, errorsByIndex := QueryRegions(ctx, regions, scan)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	count := 0
	for _, items := range perRegion {
		count += len(items)
	}
	result.Candidates = make([]Candidate, 0, count)
	for index, region := range regions {
		result.Candidates = append(result.Candidates, perRegion[index]...)
		if err := errorsByIndex[index]; err != nil {
			code := "REGION_SCAN_FAILED"
			if IsImageIncompatible(err) {
				code = "IMAGE_INCOMPATIBLE"
			}
			result.Errors = append(result.Errors, QueryError{
				Region:  region,
				Code:    code,
				Message: err.Error(),
				Err:     err,
			})
		}
	}
	Rank(result.Candidates)
	return result, nil
}

func Rank(candidates []Candidate) {
	sort.Slice(candidates, func(left, right int) bool {
		first, second := &candidates[left], &candidates[right]
		if first.Hourly != second.Hourly {
			return first.Hourly < second.Hourly
		}
		aStock, aOK := StockOrder[first.Stock]
		bStock, bOK := StockOrder[second.Stock]
		if !aOK {
			aStock = 3
		}
		if !bOK {
			bStock = 3
		}
		if aStock != bStock {
			return aStock < bStock
		}
		if first.Region != second.Region {
			return first.Region < second.Region
		}
		if first.Zone != second.Zone {
			return first.Zone < second.Zone
		}
		return first.InstanceType < second.InstanceType
	})
}

func FilterCandidates(candidates []Candidate, maxHourly float64) []Candidate {
	if maxHourly <= 0 {
		return candidates
	}
	var filtered []Candidate
	for index := range candidates {
		if candidates[index].Hourly <= maxHourly {
			if filtered != nil {
				filtered = append(filtered, candidates[index])
			}
		} else if filtered == nil {
			filtered = make([]Candidate, index, len(candidates))
			copy(filtered, candidates[:index])
		}
	}
	if filtered != nil {
		return filtered
	}
	return candidates
}

func InferArch(cpuType string) string {
	value := strings.ToLower(cpuType)
	for _, token := range []string{"ampere", "arm", "kunpeng", "altra"} {
		if strings.Contains(value, token) {
			return "arm"
		}
	}
	for _, token := range []string{"intel", "amd", "epyc", "xeon", "hygon", "zhaoxin"} {
		if strings.Contains(value, token) {
			return "x86_64"
		}
	}
	return ""
}
