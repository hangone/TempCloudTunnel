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

type ScanRegionFunc func(context.Context, string) ([]Candidate, error)

func ScanAll(ctx context.Context, regions []string, scan ScanRegionFunc) (ScanResult, error) {
	result := ScanResult{}
	if len(regions) == 0 {
		return result, fmt.Errorf("没有可扫描的地域")
	}
	workers := 8
	if len(regions) < workers {
		workers = len(regions)
	}
	type regionResult struct {
		index      int
		candidates []Candidate
		err        error
	}
	jobs := make(chan int)
	results := make(chan regionResult, len(regions))
	var group sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range jobs {
				region := regions[index]
				candidates, err := scan(ctx, region)
				results <- regionResult{index: index, candidates: candidates, err: err}
			}
		}()
	}
	go func() {
		for index := range regions {
			jobs <- index
		}
		close(jobs)
		group.Wait()
		close(results)
	}()

	perRegion := make([][]Candidate, len(regions))
	errorsByIndex := make([]error, len(regions))
	for item := range results {
		perRegion[item.index] = item.candidates
		errorsByIndex[item.index] = item.err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	for index, region := range regions {
		result.Candidates = append(result.Candidates, perRegion[index]...)
		if errorsByIndex[index] != nil {
			code := "REGION_SCAN_FAILED"
			if IsImageIncompatible(errorsByIndex[index]) {
				code = "IMAGE_INCOMPATIBLE"
			}
			result.Errors = append(result.Errors, QueryError{
				Region:  region,
				Code:    code,
				Message: errorText(errorsByIndex[index]),
				Err:     errorsByIndex[index],
			})
		}
	}
	Rank(result.Candidates)
	return result, nil
}

func Rank(candidates []Candidate) {
	sort.Slice(candidates, func(left, right int) bool {
		a := candidates[left]
		b := candidates[right]
		if a.Hourly != b.Hourly {
			return a.Hourly < b.Hourly
		}
		aStock, aOK := StockOrder[a.Stock]
		bStock, bOK := StockOrder[b.Stock]
		if !aOK {
			aStock = 3
		}
		if !bOK {
			bStock = 3
		}
		if aStock != bStock {
			return aStock < bStock
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		if a.Zone != b.Zone {
			return a.Zone < b.Zone
		}
		return a.InstanceType < b.InstanceType
	})
}

func FilterCandidates(candidates []Candidate, maxHourly float64) []Candidate {
	if maxHourly <= 0 {
		return candidates
	}
	filtered := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Hourly <= maxHourly {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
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
