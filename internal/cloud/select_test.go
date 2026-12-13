package cloud

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

func TestRankOrdersCandidates(t *testing.T) {
	tests := []struct {
		name       string
		candidates []Candidate
		want       []string
	}{
		{
			name: "price before stock",
			candidates: []Candidate{
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4", Hourly: 0.20, Stock: "EnoughStock", ImageName: "expensive"},
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4", Hourly: 0.10, Stock: "UnderStock", ImageName: "cheap"},
			},
			want: []string{"cheap", "expensive"},
		},
		{
			name: "stock order at the same price",
			candidates: []Candidate{
				{Region: "ap-shanghai", Zone: "ap-shanghai-2", InstanceType: "S5.MEDIUM4", Hourly: 0.10, Stock: "UnknownStock", ImageName: "unknown"},
				{Region: "ap-beijing", Zone: "ap-beijing-1", InstanceType: "S5.MEDIUM4", Hourly: 0.10, Stock: "UnderStock", ImageName: "under"},
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4", Hourly: 0.10, Stock: "NormalStock", ImageName: "normal"},
				{Region: "ap-nanjing", Zone: "ap-nanjing-1", InstanceType: "S5.MEDIUM4", Hourly: 0.10, Stock: "EnoughStock", ImageName: "enough"},
			},
			want: []string{"enough", "normal", "under", "unknown"},
		},
		{
			name: "region then zone then instance type",
			candidates: []Candidate{
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", ImageName: "gz-3-sa3", InstanceType: "SA3.LARGE8", Hourly: 0.10, Stock: "EnoughStock"},
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-6", ImageName: "gz-6-s5", InstanceType: "S5.LARGE16", Hourly: 0.10, Stock: "EnoughStock"},
				{Region: "ap-beijing", Zone: "ap-beijing-2", ImageName: "bj-2-s5", InstanceType: "S5.LARGE16", Hourly: 0.10, Stock: "EnoughStock"},
				{Region: "ap-beijing", Zone: "ap-beijing-1", ImageName: "bj-1-sa3", InstanceType: "SA3.LARGE8", Hourly: 0.10, Stock: "EnoughStock"},
				{Region: "ap-guangzhou", Zone: "ap-guangzhou-6", ImageName: "gz-6-sa2", InstanceType: "SA2.LARGE8", Hourly: 0.10, Stock: "EnoughStock"},
			},
			want: []string{"bj-1-sa3", "bj-2-s5", "gz-3-sa3", "gz-6-s5", "gz-6-sa2"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			Rank(test.candidates)
			got := make([]string, 0, len(test.candidates))
			for _, candidate := range test.candidates {
				got = append(got, candidate.ImageName)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("排序结果 = %v，期望 %v", got, test.want)
			}
		})
	}
}

func TestFilterCandidates(t *testing.T) {
	candidates := []Candidate{
		{ImageName: "below", Hourly: 0.019},
		{ImageName: "boundary", Hourly: 0.020},
		{ImageName: "above", Hourly: 0.021},
		{ImageName: "zero", Hourly: 0},
	}

	filtered := FilterCandidates(candidates, 0.020)
	got := make([]string, 0, len(filtered))
	for _, candidate := range filtered {
		got = append(got, candidate.ImageName)
	}
	want := []string{"below", "boundary", "zero"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("筛选结果 = %v，期望 %v", got, want)
	}

	for _, limit := range []float64{0, -1} {
		unlimited := FilterCandidates(candidates, limit)
		if len(unlimited) != len(candidates) {
			t.Fatalf("上限 %v 返回 %d 个候选，期望 %d 个", limit, len(unlimited), len(candidates))
		}
	}
}

func TestInferArch(t *testing.T) {
	tests := []struct {
		cpuType string
		want    string
	}{
		{cpuType: "Intel Xeon Platinum 8255C", want: "x86_64"},
		{cpuType: "AMD EPYC 7K62", want: "x86_64"},
		{cpuType: "Hygon C86", want: "x86_64"},
		{cpuType: "Zhaoxin KH-40000", want: "x86_64"},
		{cpuType: "Ampere Altra", want: "arm"},
		{cpuType: "Kunpeng 920", want: "arm"},
		{cpuType: "ARM64", want: "arm"},
		{cpuType: "", want: ""},
		{cpuType: "unrecognized CPU", want: ""},
	}

	for _, test := range tests {
		if got := InferArch(test.cpuType); got != test.want {
			t.Errorf("InferArch(%q) = %q，期望 %q", test.cpuType, got, test.want)
		}
	}
}

func TestScanAllClassifiesImageIncompatibleErrors(t *testing.T) {
	result, err := ScanAll(context.Background(), []string{"ap-guangzhou", "ap-beijing"}, func(_ context.Context, region string) ([]Candidate, error) {
		if region == "ap-beijing" {
			return nil, &ImageIncompatibleError{ImageID: "img-test", Region: region, Reason: "镜像与机型不兼容"}
		}
		return nil, errors.New("network unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Errors) != 2 {
		t.Fatalf("查询错误数 = %d，期望 2", len(result.Errors))
	}
	if result.Errors[0].Code != "REGION_SCAN_FAILED" {
		t.Fatalf("ap-guangzhou 错误码 = %s", result.Errors[0].Code)
	}
	if result.Errors[1].Code != "IMAGE_INCOMPATIBLE" || !IsImageIncompatible(result.Errors[1].Err) {
		t.Fatalf("ap-beijing 错误 = %#v", result.Errors[1])
	}
}

func TestQueryRegionsPreservesInputOrderAcrossConcurrentQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		regions := []string{"ap-guangzhou", "ap-beijing", "ap-shanghai"}
		busy := errors.New("unavailable")
		started := time.Now()
		items, failures := QueryRegions(t.Context(), regions, func(_ context.Context, region string) ([]string, error) {
			if region == "ap-beijing" {
				return nil, busy
			}
			time.Sleep(time.Second)
			return []string{region}, nil
		})
		if time.Since(started) != time.Second || !reflect.DeepEqual(items, [][]string{{regions[0]}, nil, {regions[2]}}) ||
			!reflect.DeepEqual(failures, []error{nil, busy, nil}) {
			t.Fatalf("elapsed=%s items=%v errors=%v", time.Since(started), items, failures)
		}
	})
}
