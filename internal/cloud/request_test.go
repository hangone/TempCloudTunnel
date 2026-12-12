package cloud

import "testing"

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
