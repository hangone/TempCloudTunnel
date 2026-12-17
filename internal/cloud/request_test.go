package cloud

import (
	"context"
	"errors"
	"net/url"
	"strings"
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

func TestRegionCandidatesPriceFallbackAndChargeUnit(t *testing.T) {
	item := func(instanceType, zone, unit string, discount, unitPrice float64) *cvm.InstanceTypeQuotaItem {
		return &cvm.InstanceTypeQuotaItem{
			Zone: &zone, InstanceType: &instanceType, Status: new("SELL"), StatusCategory: new("NormalStock"),
			InstanceChargeType: new(SpotChargeType), CpuType: new("AMD EPYC"),
			Price: &cvm.ItemPrice{
				ChargeUnit:        &unit,
				UnitPriceDiscount: &discount,
				UnitPrice:         &unitPrice,
			},
		}
	}
	items := []*cvm.InstanceTypeQuotaItem{
		item("discount", "a", "HOUR", 0.08, 0.20),
		item("fallback", "b", "", 0, 0.15),
		item("no-price", "c", "HOUR", 0, 0),
		item("monthly", "d", "MONTH", 0.01, 0.01),
		item("over", "e", "HOUR", 0, 0.50),
	}
	calls := 0
	candidates, err := regionCandidates("ap-guangzhou", ScanOptions{MaxHourly: 0.20}, items, func(instanceType, _ string) (ImageCandidate, error) {
		calls++
		return ImageCandidate{ID: "img-" + instanceType, Architecture: "x86_64"}, nil
	})
	if err != nil {
		t.Fatalf("regionCandidates 返回错误：%v", err)
	}
	if calls != 2 || len(candidates) != 2 {
		t.Fatalf("lookups=%d candidates=%v", calls, candidates)
	}
	if candidates[0].InstanceType != "discount" || candidates[0].Hourly != 0.08 {
		t.Fatalf("折扣价候选 = %#v", candidates[0])
	}
	if candidates[1].InstanceType != "fallback" || candidates[1].Hourly != 0.15 {
		t.Fatalf("UnitPrice 回退候选 = %#v", candidates[1])
	}
}

func TestRegionCandidatesRejectsUnknownArchitectureForAutoImage(t *testing.T) {
	zone := "ap-guangzhou-3"
	instanceType := "S5.MEDIUM4"
	price := 0.1
	items := []*cvm.InstanceTypeQuotaItem{{
		Zone: &zone, InstanceType: &instanceType, Status: new("SELL"), StatusCategory: new("NormalStock"),
		InstanceChargeType: new(SpotChargeType), CpuType: new("Mystery CPU"),
		Price: &cvm.ItemPrice{ChargeUnit: new("HOUR"), UnitPriceDiscount: &price},
	}}
	calls := 0
	candidates, err := regionCandidates("ap-guangzhou", ScanOptions{}, items, func(_, _ string) (ImageCandidate, error) {
		calls++
		return ImageCandidate{ID: "img-auto", Architecture: "x86_64"}, nil
	})
	if err == nil || len(candidates) != 0 || calls != 0 {
		t.Fatalf("未知架构自动选镜像 candidates=%v calls=%d err=%v", candidates, calls, err)
	}
	if !strings.Contains(err.Error(), "--image-id") {
		t.Fatalf("错误未提示 --image-id：%v", err)
	}

	candidates, err = regionCandidates("ap-guangzhou", ScanOptions{ImageID: "img-explicit"}, items, func(_, _ string) (ImageCandidate, error) {
		calls++
		return ImageCandidate{ID: "img-explicit", Architecture: "x86_64"}, nil
	})
	if err != nil || len(candidates) != 1 || calls != 1 || candidates[0].ImageID != "img-explicit" || candidates[0].Arch != "x86_64" {
		t.Fatalf("显式镜像候选 candidates=%v calls=%d err=%v", candidates, calls, err)
	}

	candidates, err = regionCandidates("ap-guangzhou", ScanOptions{ImageID: "img-explicit"}, items, func(_, _ string) (ImageCandidate, error) {
		return ImageCandidate{ID: "img-explicit"}, nil
	})
	if err == nil || len(candidates) != 0 {
		t.Fatalf("空架构显式镜像 candidates=%v err=%v", candidates, err)
	}
}

func TestRegionCandidatesCachesImageFailures(t *testing.T) {
	item := func(zone string) *cvm.InstanceTypeQuotaItem {
		instanceType := "S5.MEDIUM4"
		price := 0.1
		return &cvm.InstanceTypeQuotaItem{
			Zone: &zone, InstanceType: &instanceType, Status: new("SELL"), StatusCategory: new("NormalStock"),
			InstanceChargeType: new(SpotChargeType), CpuType: new("AMD EPYC"),
			Price: &cvm.ItemPrice{ChargeUnit: new("HOUR"), UnitPriceDiscount: &price},
		}
	}
	calls := 0
	failure := errors.New("镜像查询失败")
	_, err := regionCandidates("ap-guangzhou", ScanOptions{}, []*cvm.InstanceTypeQuotaItem{item("a"), item("b")}, func(_, _ string) (ImageCandidate, error) {
		calls++
		return ImageCandidate{}, failure
	})
	if calls != 1 {
		t.Fatalf("相同 (instanceType,arch) 失败查询调用 %d 次，期望 1 次", calls)
	}
	if !errors.Is(err, failure) {
		t.Fatalf("错误 = %v，期望保留镜像查询失败原因", err)
	}
}

func TestIsSellableSpot(t *testing.T) {
	item := func(status, category string, gpu int64, gpuCount float64, fpga int64, chargeType string) *cvm.InstanceTypeQuotaItem {
		return &cvm.InstanceTypeQuotaItem{
			Status: &status, StatusCategory: &category, Gpu: &gpu, GpuCount: &gpuCount, Fpga: &fpga,
			InstanceChargeType: &chargeType,
		}
	}
	cases := []struct {
		name string
		item *cvm.InstanceTypeQuotaItem
		want bool
	}{
		{name: "nil", item: nil, want: false},
		{name: "正常库存", item: item("SELL", "EnoughStock", 0, 0, 0, SpotChargeType), want: true},
		{name: "未知库存", item: item("SELL", "", 0, 0, 0, SpotChargeType), want: true},
		{name: "其他库存标签", item: item("SELL", "UnknownCategory", 0, 0, 0, SpotChargeType), want: true},
		{name: "空状态", item: item("", "EnoughStock", 0, 0, 0, SpotChargeType), want: false},
		{name: "未上架状态", item: item("UNSELL", "EnoughStock", 0, 0, 0, SpotChargeType), want: false},
		{name: "售罄状态", item: item("SOLD_OUT", "EnoughStock", 0, 0, 0, SpotChargeType), want: false},
		{name: "无库存", item: item("SELL", "WithoutStock", 0, 0, 0, SpotChargeType), want: false},
		{name: "GPU", item: item("SELL", "EnoughStock", 1, 0, 0, SpotChargeType), want: false},
		{name: "GPU 数量", item: item("SELL", "EnoughStock", 0, 1, 0, SpotChargeType), want: false},
		{name: "FPGA", item: item("SELL", "EnoughStock", 0, 0, 1, SpotChargeType), want: false},
		{name: "非抢占式", item: item("SELL", "EnoughStock", 0, 0, 0, "POSTPAID_BY_HOUR"), want: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := isSellableSpot(testCase.item); got != testCase.want {
				t.Fatalf("isSellableSpot = %v，期望 %v", got, testCase.want)
			}
		})
	}
}

func TestSecurityGroupRequestFields(t *testing.T) {
	request := newSecurityGroupRequest("tct-test", "203.0.113.10/32", 2222, "run-test")
	if value(request.GroupName) != "tct-test" || value(request.GroupDescription) != "TempCloudTunnel local SOCKS5 proxy" {
		t.Fatalf("安全组名称或描述 = %q / %q", value(request.GroupName), value(request.GroupDescription))
	}
	tags := map[string]string{}
	for _, tag := range request.Tags {
		tags[value(tag.Key)] = value(tag.Value)
	}
	if tags["ManagedBy"] != "tct" || tags["Purpose"] != "socks5" || tags["TCTRunID"] != "run-test" {
		t.Fatalf("安全组标签 = %v", tags)
	}
	if request.SecurityGroupPolicySet == nil ||
		len(request.SecurityGroupPolicySet.Ingress) != 1 ||
		len(request.SecurityGroupPolicySet.Egress) != 1 {
		t.Fatalf("安全组规则集合 = %#v", request.SecurityGroupPolicySet)
	}
	ingress := request.SecurityGroupPolicySet.Ingress[0]
	if value(ingress.Protocol) != "TCP" || value(ingress.Port) != "2222" ||
		value(ingress.CidrBlock) != "203.0.113.10/32" || value(ingress.Action) != "ACCEPT" {
		t.Fatalf("入站规则 = %#v", ingress)
	}
	egress := request.SecurityGroupPolicySet.Egress[0]
	if value(egress.Protocol) != "ALL" || value(egress.Port) != "all" ||
		value(egress.CidrBlock) != "0.0.0.0/0" || value(egress.Action) != "ACCEPT" {
		t.Fatalf("出站规则 = %#v", egress)
	}
}

func TestCreateSecurityGroupValidatesInputBeforeRequest(t *testing.T) {
	client, err := NewTencentClient(Credentials{SecretID: "id", SecretKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateSecurityGroup(context.Background(), "ap-guangzhou", "not-an-ip", "sg", 22, "run-test"); err == nil || !strings.Contains(err.Error(), "安全组来源") {
		t.Fatalf("非法来源错误 = %v", err)
	}
	if _, err := client.CreateSecurityGroup(context.Background(), "ap-guangzhou", "203.0.113.0/24", "sg", 0, "run-test"); err == nil || !strings.Contains(err.Error(), "SSH 端口无效") {
		t.Fatalf("非法端口错误 = %v", err)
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
	if !isResponseParseError(&tcerr.TencentCloudSDKError{Code: "ClientError.ParseJsonError"}) {
		t.Fatal("ClientError.ParseJsonError 未被识别为响应解析失败")
	}
}

func TestNotFoundErrorMatchesResourceIDs(t *testing.T) {
	for _, code := range []string{
		"InvalidInstanceId.NotFound",
		"ResourceNotFound.InvalidInstanceIdNotFound",
		"InvalidSecurityGroupId.NotFound",
		"InvalidSecurityGroupID.NotFound",
	} {
		if !isNotFoundError(&tcerr.TencentCloudSDKError{Code: code}) {
			t.Fatalf("%s 未识别为资源不存在", code)
		}
	}
}

func TestNormalizeIPv4SourceValidation(t *testing.T) {
	valid := map[string]string{
		"":                 "0.0.0.0/0",
		"  ":               "0.0.0.0/0",
		"0.0.0.0/0":        "0.0.0.0/0",
		"203.0.113.10":     "203.0.113.10/32",
		" 203.0.113.0/24 ": "203.0.113.0/24",
		"203.0.113.10/24":  "203.0.113.0/24",
		"192.0.2.1/32":     "192.0.2.1/32",
	}
	for source, expected := range valid {
		got, err := normalizeIPv4Source(source)
		if err != nil || got != expected {
			t.Fatalf("normalizeIPv4Source(%q) = %q, %v，期望 %q", source, got, err, expected)
		}
	}
	invalid := []string{
		"not-an-ip",
		"203.0.113.999",
		"203.0.113.10/33",
		"203.0.113.0/",
		"203.0.113.10/-1",
		"2001:db8::1",
		"2001:db8::/64",
		"::ffff:192.0.2.1",
		"::ffff:192.0.2.1/128",
		"203.0.113.10 / 24",
	}
	for _, source := range invalid {
		if got, err := normalizeIPv4Source(source); err == nil || got != "" {
			t.Fatalf("normalizeIPv4Source(%q) = %q, %v，期望错误", source, got, err)
		}
	}
}

func TestNewTencentClientUsesTokenAndCachesClients(t *testing.T) {
	client, err := NewTencentClient(Credentials{SecretID: "id", SecretKey: "key", Token: "token-value"})
	if err != nil {
		t.Fatal(err)
	}
	if secretID, secretKey, token := client.credential.GetCredential(); secretID != "id" || secretKey != "key" || token != "token-value" {
		t.Fatalf("凭据 = %q / %q / %q", secretID, secretKey, token)
	}
	plain, err := NewTencentClient(Credentials{SecretID: "id", SecretKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.credential.GetToken() != "" {
		t.Fatalf("未提供 Token 时凭据携带 Token %q", plain.credential.GetToken())
	}
	if _, err := NewTencentClient(Credentials{SecretID: "id"}); err == nil {
		t.Fatal("缺少 SecretKey 时创建客户端成功")
	}

	firstCVM, err := client.cvm("ap-guangzhou")
	if err != nil {
		t.Fatal(err)
	}
	secondCVM, err := client.cvm("ap-guangzhou")
	if err != nil {
		t.Fatal(err)
	}
	otherCVM, err := client.cvm("ap-beijing")
	if err != nil {
		t.Fatal(err)
	}
	if firstCVM != secondCVM || firstCVM == otherCVM {
		t.Fatalf("CVM 客户端缓存未按地域复用")
	}
	firstVPC, err := client.vpc("ap-guangzhou")
	if err != nil {
		t.Fatal(err)
	}
	secondVPC, err := client.vpc("ap-guangzhou")
	if err != nil {
		t.Fatal(err)
	}
	if firstVPC != secondVPC {
		t.Fatalf("VPC 客户端缓存未按地域复用")
	}

	cvmProfile := newCVMProfile()
	if cvmProfile.NetworkFailureMaxRetries != 3 || cvmProfile.RateLimitExceededMaxRetries != 3 ||
		cvmProfile.HttpProfile.Endpoint != "cvm.tencentcloudapi.com" {
		t.Fatalf("CVM 客户端配置 = %#v", cvmProfile)
	}
	vpcProfile := newVPCProfile()
	if vpcProfile.NetworkFailureMaxRetries != 3 || vpcProfile.RateLimitExceededMaxRetries != 3 ||
		vpcProfile.HttpProfile.Endpoint != "vpc.tencentcloudapi.com" {
		t.Fatalf("VPC 客户端配置 = %#v", vpcProfile)
	}
}

func TestIsRetryableError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "限流", err: &tcerr.TencentCloudSDKError{Code: "RequestLimitExceeded"}, want: true},
		{name: "限流子码", err: &tcerr.TencentCloudSDKError{Code: "RequestLimitExceeded.UinLimitExceeded"}, want: true},
		{name: "网络错误", err: &tcerr.TencentCloudSDKError{Code: "ClientError.NetworkError"}, want: true},
		{name: "IO 错误", err: &tcerr.TencentCloudSDKError{Code: "ClientError.IOError"}, want: true},
		{name: "HTTP 状态错误", err: &tcerr.TencentCloudSDKError{Code: "ClientError.HttpStatusCodeError"}, want: true},
		{name: "ResourceInUse", err: &tcerr.TencentCloudSDKError{Code: "ResourceInUse"}, want: true},
		{name: "ResourceInUse 子码", err: &tcerr.TencentCloudSDKError{Code: "ResourceInUse.SecurityGroup"}, want: true},
		{name: "内部错误", err: &tcerr.TencentCloudSDKError{Code: "InternalError"}, want: true},
		{name: "底层网络错误", err: &url.Error{Op: "Get", URL: "https://example.com", Err: errors.New("connection refused")}, want: true},
		{name: "安全组占用", err: errors.Join(ErrSecurityGroupInUse, errors.New("in use")), want: true},
		{name: "实例创建中受理终止", err: errors.Join(ErrInstanceTerminationPending, errors.New("pending")), want: true},
		{name: "鉴权错误", err: &tcerr.TencentCloudSDKError{Code: "AuthFailure.SecretIdNotFound"}, want: false},
		{name: "参数错误", err: &tcerr.TencentCloudSDKError{Code: "InvalidParameterValue"}, want: false},
		{name: "取消", err: context.Canceled, want: false},
		{name: "超时上下文", err: context.DeadlineExceeded, want: false},
		{name: "普通错误", err: errors.New("boom"), want: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := IsRetryableError(testCase.err); got != testCase.want {
				t.Fatalf("IsRetryableError = %v，期望 %v", got, testCase.want)
			}
			if got := isRetryableCloudError(testCase.err); got != testCase.want {
				t.Fatalf("isRetryableCloudError = %v，期望 %v", got, testCase.want)
			}
			if got := IsRetryableCloudError(testCase.err); got != testCase.want {
				t.Fatalf("IsRetryableCloudError = %v，期望 %v", got, testCase.want)
			}
		})
	}
}
