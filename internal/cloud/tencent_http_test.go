package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type capturedCloudRequest struct {
	Header http.Header
	Body   map[string]any
}

func newHTTPTencentClient(t *testing.T, handler http.HandlerFunc) *TencentClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewTencentClient(Credentials{
		SecretID:  "secret-id",
		SecretKey: "secret-key",
		Token:     "session-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	host := strings.TrimPrefix(server.URL, "http://")
	client.cvmEndpoint = host
	client.vpcEndpoint = host
	client.httpScheme = "HTTP"
	return client
}

func jsonResponse(t *testing.T, body string) http.HandlerFunc {
	t.Helper()
	return func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, body)
	}
}

func decodeCloudBody(t *testing.T, request *http.Request) map[string]any {
	t.Helper()
	content, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(content, &body); err != nil {
		t.Fatalf("请求体不是有效 JSON：%v；内容 = %s", err, content)
	}
	return body
}

func mapField(t *testing.T, value map[string]any, key string) map[string]any {
	t.Helper()
	field, ok := value[key].(map[string]any)
	if !ok {
		t.Fatalf("字段 %s 类型 = %T，期望对象；父对象 = %#v", key, value[key], value)
	}
	return field
}

func listField(t *testing.T, value map[string]any, key string) []any {
	t.Helper()
	field, ok := value[key].([]any)
	if !ok {
		t.Fatalf("字段 %s 类型 = %T，期望数组；父对象 = %#v", key, value[key], value)
	}
	return field
}

func tagValues(t *testing.T, tags []any) map[string]string {
	t.Helper()
	values := make(map[string]string, len(tags))
	for _, item := range tags {
		tag, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("标签类型 = %T", item)
		}
		key, _ := tag["Key"].(string)
		value, _ := tag["Value"].(string)
		values[key] = value
	}
	return values
}

func TestTencentClientCreateInstanceHTTPRequest(t *testing.T) {
	captured := make(chan capturedCloudRequest, 1)
	client := newHTTPTencentClient(t, func(writer http.ResponseWriter, request *http.Request) {
		captured <- capturedCloudRequest{Header: request.Header.Clone(), Body: decodeCloudBody(t, request)}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"Response":{"RequestId":"req-http","InstanceIdSet":["ins-http"]}}`)
	})
	instanceID, err := client.CreateInstance(context.Background(), "ap-guangzhou", CreateRequest{
		Zone:              "ap-guangzhou-3",
		InstanceType:      "S5.MEDIUM4",
		ImageID:           "img-http",
		InstanceName:      "TempCloudTunnel-http",
		Password:          "test-password",
		SecurityGroupID:   "sg-http",
		ClientToken:       "client-token",
		RunID:             "run-http",
		InternetBandwidth: 10,
		MaxHourly:         0.125,
	})
	if err != nil {
		t.Fatalf("CreateInstance 返回错误：%v", err)
	}
	if instanceID != "ins-http" {
		t.Fatalf("实例 ID = %q，期望 ins-http", instanceID)
	}
	request := <-captured
	for header, expected := range map[string]string{
		"X-TC-Action":  "RunInstances",
		"X-TC-Version": "2017-03-12",
		"X-TC-Region":  "ap-guangzhou",
		"X-TC-Token":   "session-token",
	} {
		if actual := request.Header.Get(header); actual != expected {
			t.Fatalf("请求头 %s = %q，期望 %q", header, actual, expected)
		}
	}
	if authorization := request.Header.Get("Authorization"); !strings.HasPrefix(authorization, "TC3-HMAC-SHA256 ") {
		t.Fatalf("Authorization = %q，期望 TC3-HMAC-SHA256 签名", authorization)
	}
	body := request.Body
	if body["InstanceChargeType"] != SpotChargeType || body["ImageId"] != "img-http" ||
		body["InstanceType"] != "S5.MEDIUM4" || body["InstanceName"] != "TempCloudTunnel-http" ||
		body["InstanceCount"] != float64(1) || body["ClientToken"] != "client-token" {
		t.Fatalf("RunInstances 基础字段 = %#v", body)
	}
	if placement := mapField(t, body, "Placement"); placement["Zone"] != "ap-guangzhou-3" {
		t.Fatalf("Placement = %#v", placement)
	}
	if login := mapField(t, body, "LoginSettings"); login["Password"] != "test-password" {
		t.Fatalf("LoginSettings = %#v", login)
	}
	groups := listField(t, body, "SecurityGroupIds")
	if len(groups) != 1 || groups[0] != "sg-http" {
		t.Fatalf("SecurityGroupIds = %#v", groups)
	}
	market := mapField(t, body, "InstanceMarketOptions")
	if market["MarketType"] != "spot" {
		t.Fatalf("InstanceMarketOptions = %#v", market)
	}
	if spot := mapField(t, market, "SpotOptions"); spot["MaxPrice"] != "0.125000" {
		t.Fatalf("SpotOptions = %#v", spot)
	}
	internet := mapField(t, body, "InternetAccessible")
	if internet["InternetChargeType"] != "TRAFFIC_POSTPAID_BY_HOUR" ||
		internet["InternetMaxBandwidthOut"] != float64(10) || internet["PublicIpAssigned"] != true {
		t.Fatalf("InternetAccessible = %#v", internet)
	}
	specifications := listField(t, body, "TagSpecification")
	if len(specifications) != 1 {
		t.Fatalf("TagSpecification = %#v", specifications)
	}
	specification := specifications[0].(map[string]any)
	if specification["ResourceType"] != "instance" {
		t.Fatalf("TagSpecification.ResourceType = %v", specification["ResourceType"])
	}
	tags := tagValues(t, listField(t, specification, "Tags"))
	if tags["ManagedBy"] != "tct" || tags["Purpose"] != "socks5" || tags["TCTRunID"] != "run-http" {
		t.Fatalf("实例标签 = %#v", tags)
	}
}

func TestTencentClientCreateSecurityGroupHTTPRequest(t *testing.T) {
	captured := make(chan capturedCloudRequest, 1)
	client := newHTTPTencentClient(t, func(writer http.ResponseWriter, request *http.Request) {
		captured <- capturedCloudRequest{Header: request.Header.Clone(), Body: decodeCloudBody(t, request)}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"Response":{"RequestId":"req-sg","SecurityGroup":{"SecurityGroupId":"sg-http"}}}`)
	})
	groupID, err := client.CreateSecurityGroup(context.Background(), "ap-beijing", "203.0.113.10/32", "tct-http", 2222, "run-http")
	if err != nil {
		t.Fatalf("CreateSecurityGroup 返回错误：%v", err)
	}
	if groupID != "sg-http" {
		t.Fatalf("安全组 ID = %q，期望 sg-http", groupID)
	}
	request := <-captured
	for header, expected := range map[string]string{
		"X-TC-Action":  "CreateSecurityGroupWithPolicies",
		"X-TC-Version": "2017-03-12",
		"X-TC-Region":  "ap-beijing",
		"X-TC-Token":   "session-token",
	} {
		if actual := request.Header.Get(header); actual != expected {
			t.Fatalf("请求头 %s = %q，期望 %q", header, actual, expected)
		}
	}
	body := request.Body
	if body["GroupName"] != "tct-http" || body["GroupDescription"] != "TempCloudTunnel local SOCKS5 proxy" {
		t.Fatalf("安全组名称或描述 = %#v", body)
	}
	tags := tagValues(t, listField(t, body, "Tags"))
	if tags["ManagedBy"] != "tct" || tags["Purpose"] != "socks5" || tags["TCTRunID"] != "run-http" {
		t.Fatalf("安全组标签 = %#v", tags)
	}
	policies := mapField(t, body, "SecurityGroupPolicySet")
	ingress := listField(t, policies, "Ingress")
	egress := listField(t, policies, "Egress")
	if len(ingress) != 1 || len(egress) != 1 {
		t.Fatalf("安全组规则 = %#v", policies)
	}
	ingressRule := ingress[0].(map[string]any)
	if ingressRule["Protocol"] != "TCP" || ingressRule["Port"] != "2222" ||
		ingressRule["CidrBlock"] != "203.0.113.10/32" || ingressRule["Action"] != "ACCEPT" {
		t.Fatalf("入站规则 = %#v", ingressRule)
	}
	egressRule := egress[0].(map[string]any)
	if egressRule["Protocol"] != "ALL" || egressRule["Port"] != "all" ||
		egressRule["CidrBlock"] != "0.0.0.0/0" || egressRule["Action"] != "ACCEPT" {
		t.Fatalf("出站规则 = %#v", egressRule)
	}
}

func TestTencentClientScanRegionHTTPFilters(t *testing.T) {
	captured := make(chan capturedCloudRequest, 1)
	client := newHTTPTencentClient(t, func(writer http.ResponseWriter, request *http.Request) {
		captured <- capturedCloudRequest{Header: request.Header.Clone(), Body: decodeCloudBody(t, request)}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"Response":{"RequestId":"req-scan","InstanceTypeQuotaSet":[]}}`)
	})
	candidates, err := client.ScanRegion(context.Background(), "ap-guangzhou", ScanOptions{
		Zone:         "ap-guangzhou-3",
		InstanceType: "S5.MEDIUM4",
	})
	if err != nil {
		t.Fatalf("ScanRegion 返回错误：%v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("候选实例 = %#v，期望为空", candidates)
	}
	request := <-captured
	if request.Header.Get("X-TC-Action") != "DescribeZoneInstanceConfigInfos" {
		t.Fatalf("X-TC-Action = %q", request.Header.Get("X-TC-Action"))
	}
	filters := listField(t, request.Body, "Filters")
	if len(filters) != 3 {
		t.Fatalf("Filters = %#v，期望 3 项", filters)
	}
	byName := make(map[string]string, len(filters))
	for _, item := range filters {
		filter := item.(map[string]any)
		name, _ := filter["Name"].(string)
		values := listField(t, filter, "Values")
		if len(values) != 1 {
			t.Fatalf("过滤器 %s 的 Values = %#v", name, values)
		}
		byName[name] = values[0].(string)
	}
	if byName["instance-charge-type"] != SpotChargeType ||
		byName["zone"] != "ap-guangzhou-3" ||
		byName["instance-type"] != "S5.MEDIUM4" {
		t.Fatalf("Filters = %#v", byName)
	}
}

func TestTencentClientRejectsMissingSecurityGroupIDResponse(t *testing.T) {
	cases := []string{
		`{"Response":{"RequestId":"req-sg"}}`,
		`{"Response":{"RequestId":"req-sg","SecurityGroup":{}}}`,
		`{"Response":{"RequestId":"req-sg","SecurityGroup":{"SecurityGroupId":""}}}`,
	}
	for _, response := range cases {
		client := newHTTPTencentClient(t, jsonResponse(t, response))
		if groupID, err := client.CreateSecurityGroup(context.Background(), "ap-guangzhou", "203.0.113.10/32", "tct", 22, "run-http"); err == nil ||
			groupID != "" {
			t.Fatalf("响应 %s 创建安全组返回 %q, %v，期望错误", response, groupID, err)
		}
	}
}

func TestTencentClientDeleteSecurityGroupHTTPRequest(t *testing.T) {
	var requests atomic.Int32
	captured := make(chan capturedCloudRequest, 1)
	client := newHTTPTencentClient(t, func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		captured <- capturedCloudRequest{Header: request.Header.Clone(), Body: decodeCloudBody(t, request)}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"Response":{"RequestId":"req-delete"}}`)
	})
	if err := client.DeleteSecurityGroup(context.Background(), "ap-guangzhou", "   "); err == nil {
		t.Fatal("空安全组 ID 返回 nil")
	}
	if requests.Load() != 0 {
		t.Fatalf("空安全组 ID 发出了 %d 个请求", requests.Load())
	}
	if err := client.DeleteSecurityGroup(context.Background(), "ap-shanghai", "sg-delete"); err != nil {
		t.Fatalf("DeleteSecurityGroup 返回错误：%v", err)
	}
	request := <-captured
	for header, expected := range map[string]string{
		"X-TC-Action":  "DeleteSecurityGroup",
		"X-TC-Version": "2017-03-12",
		"X-TC-Region":  "ap-shanghai",
	} {
		if actual := request.Header.Get(header); actual != expected {
			t.Fatalf("请求头 %s = %q，期望 %q", header, actual, expected)
		}
	}
	if request.Body["SecurityGroupId"] != "sg-delete" {
		t.Fatalf("删除请求体 = %#v", request.Body)
	}
}

func TestTencentClientDeleteSecurityGroupErrors(t *testing.T) {
	cases := []struct {
		name    string
		code    string
		message string
		inUse   bool
		wantNil bool
	}{
		{name: "正在使用", code: "ResourceInUse", message: "安全组正在使用", inUse: true},
		{name: "不存在", code: "InvalidSecurityGroupId.NotFound", message: "安全组不存在", wantNil: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			client := newHTTPTencentClient(t, jsonResponse(t,
				`{"Response":{"Error":{"Code":"`+test.code+`","Message":"`+test.message+`"},"RequestId":"req-error"}}`))
			err := client.DeleteSecurityGroup(context.Background(), "ap-guangzhou", "sg-error")
			if test.wantNil {
				if err != nil {
					t.Fatalf("不存在错误应视为已删除：%v", err)
				}
				return
			}
			if test.inUse {
				if !errors.Is(err, ErrSecurityGroupInUse) {
					t.Fatalf("错误 = %v，期望 ErrSecurityGroupInUse", err)
				}
				if !strings.Contains(err.Error(), "sg-error") || !strings.Contains(err.Error(), test.message) {
					t.Fatalf("错误文本 = %q", err.Error())
				}
			}
		})
	}
}

func TestNewTencentClientTrimsCredentials(t *testing.T) {
	client, err := NewTencentClient(Credentials{
		SecretID:  "  secret-id  ",
		SecretKey: "  secret-key  ",
		Token:     "  session-token  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	secretID, secretKey, token := client.credential.GetCredential()
	if secretID != "secret-id" || secretKey != "secret-key" || token != "session-token" {
		t.Fatalf("凭据 = %q / %q / %q", secretID, secretKey, token)
	}
	plain, err := NewTencentClient(Credentials{SecretID: " id ", SecretKey: " key ", Token: "   "})
	if err != nil {
		t.Fatal(err)
	}
	if plain.credential.GetToken() != "" {
		t.Fatalf("空白 Token 被保留为 %q", plain.credential.GetToken())
	}
}
