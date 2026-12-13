package cloud

import (
	"testing"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
)

func TestRegionCandidatesFilterBeforeImageLookup(t *testing.T) {
	item := func(instanceType, zone string, price float64) *cvm.InstanceTypeQuotaItem {
		return &cvm.InstanceTypeQuotaItem{
			Zone: &zone, InstanceType: &instanceType, Status: new("SELL"), StatusCategory: new("NormalStock"),
			InstanceChargeType: new(SpotChargeType), CpuType: new("AMD EPYC"),
			Price: &cvm.ItemPrice{ChargeUnit: new("HOUR"), UnitPriceDiscount: &price},
		}
	}
	items := []*cvm.InstanceTypeQuotaItem{nil, item("expensive", "a", 0.2), item("small", "a", 0.1), item("small", "b", 0.09), item("other", "a", 0.1)}
	calls := 0
	options := ScanOptions{MaxHourly: 0.1, ImageID: "custom"}
	candidates, err := regionCandidates("region", options, items, func(instanceType, arch string) (ImageCandidate, error) {
		calls++
		if instanceType == "other" {
			return ImageCandidate{}, &ImageIncompatibleError{ImageID: "custom"}
		}
		return ImageCandidate{ID: "custom", Architecture: arch}, nil
	})
	if err != nil || calls != 2 || len(candidates) != 2 || candidates[0].Zone != "a" || candidates[1].Zone != "b" {
		t.Fatalf("lookups=%d candidates=%v error=%v", calls, candidates, err)
	}
}

func TestNewRunInstancesRequestCarriesSpotMaxPrice(t *testing.T) {
	request := newRunInstancesRequest(CreateRequest{
		Zone:              "ap-guangzhou-3",
		InstanceType:      "S5.MEDIUM4",
		ImageID:           "img-test",
		InstanceName:      "tct",
		Password:          "test-password",
		SecurityGroupID:   "sg-test",
		ClientToken:       "tct-test",
		RunID:             "run-test",
		InternetBandwidth: 10,
		MaxHourly:         0.125,
	})
	if request.InstanceMarketOptions == nil ||
		request.InstanceMarketOptions.MarketType == nil ||
		*request.InstanceMarketOptions.MarketType != "spot" {
		t.Fatalf("抢占式市场参数缺失：%#v", request.InstanceMarketOptions)
	}
	spot := request.InstanceMarketOptions.SpotOptions
	if spot == nil || spot.MaxPrice == nil || *spot.MaxPrice != "0.125000" {
		t.Fatalf("抢占式最高价 = %#v", spot)
	}
}

func TestNewRunInstancesRequestOmitsMaxPriceWithoutLimit(t *testing.T) {
	request := newRunInstancesRequest(CreateRequest{
		Zone:            "ap-guangzhou-3",
		InstanceType:    "S5.MEDIUM4",
		ImageID:         "img-test",
		InstanceName:    "tct",
		Password:        "test-password",
		SecurityGroupID: "sg-test",
		ClientToken:     "tct-test",
		RunID:           "run-test",
	})
	if request.InstanceMarketOptions != nil {
		t.Fatalf("未设置价格上限时写入抢占式市场参数：%#v", request.InstanceMarketOptions)
	}
}

func TestNotFoundErrorRejectsAuthFailure(t *testing.T) {
	err := &tcerr.TencentCloudSDKError{Code: "AuthFailure.SecretIdNotFound", Message: "凭据不存在"}
	if isNotFoundError(err) {
		t.Fatal("AuthFailure.SecretIdNotFound 被误判为资源不存在")
	}
	if isNotFoundError(&tcerr.TencentCloudSDKError{Code: "UnauthorizedOperation"}) {
		t.Fatal("UnauthorizedOperation 被误判为资源不存在")
	}
}

func TestNotFoundErrorMatchesResourceIDs(t *testing.T) {
	for _, code := range []string{
		"InvalidInstanceId.NotFound",
		"InvalidSecurityGroupId.NotFound",
		"InvalidSecurityGroupID.NotFound",
	} {
		if !isNotFoundError(&tcerr.TencentCloudSDKError{Code: code}) {
			t.Fatalf("%s 未识别为资源不存在", code)
		}
	}
}
