package cloud

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
	vpc "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/vpc/v20170312"
)

const (
	imagePageSize          = 100
	instanceReadyTimeout   = 5 * time.Minute
	resourceCleanupTimeout = 2 * time.Minute
	runIDTagKey            = "TCTRunID"
	networkRetryCount      = 3
)

type TencentClient struct {
	credential *common.Credential
}

func NewTencentClient(credentials Credentials) (*TencentClient, error) {
	if strings.TrimSpace(credentials.SecretID) == "" || strings.TrimSpace(credentials.SecretKey) == "" {
		return nil, fmt.Errorf("腾讯云 SecretId 和 SecretKey 必须同时提供")
	}
	return &TencentClient{
		credential: common.NewCredential(credentials.SecretID, credentials.SecretKey),
	}, nil
}

func (client *TencentClient) cvm(region string) (*cvm.Client, error) {
	httpProfile := profile.NewHttpProfile()
	httpProfile.Endpoint = "cvm.tencentcloudapi.com"
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile = httpProfile
	clientProfile.Language = "zh-CN"
	clientProfile.NetworkFailureMaxRetries = networkRetryCount
	return cvm.NewClient(client.credential, region, clientProfile)
}

func (client *TencentClient) vpc(region string) (*vpc.Client, error) {
	httpProfile := profile.NewHttpProfile()
	httpProfile.Endpoint = "vpc.tencentcloudapi.com"
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile = httpProfile
	clientProfile.Language = "zh-CN"
	return vpc.NewClient(client.credential, region, clientProfile)
}

func (client *TencentClient) Regions(ctx context.Context) ([]string, error) {
	cvmClient, err := client.cvm(BootstrapRegion)
	if err != nil {
		return nil, err
	}
	response, err := cvmClient.DescribeRegionsWithContext(ctx, cvm.NewDescribeRegionsRequest())
	if err != nil {
		return nil, err
	}
	regions := make([]string, 0, len(response.Response.RegionSet))
	for _, item := range response.Response.RegionSet {
		if item.Region == nil || *item.Region == "" {
			continue
		}
		if item.RegionState != nil && *item.RegionState != "" && *item.RegionState != "AVAILABLE" {
			continue
		}
		regions = append(regions, *item.Region)
	}
	if len(regions) == 0 {
		return nil, fmt.Errorf("腾讯云没有返回可访问地域")
	}
	sort.Strings(regions)
	return regions, nil
}

func (client *TencentClient) ScanRegion(ctx context.Context, region string, options ScanOptions) ([]Candidate, error) {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := cvm.NewDescribeZoneInstanceConfigInfosRequest()
	filter := cvm.Filter{
		Name:   common.StringPtr("instance-charge-type"),
		Values: common.StringPtrs([]string{SpotChargeType}),
	}
	request.Filters = []*cvm.Filter{&filter}
	response, err := cvmClient.DescribeZoneInstanceConfigInfosWithContext(ctx, request)
	if err != nil {
		return nil, err
	}

	return regionCandidates(region, options, response.Response.InstanceTypeQuotaSet, func(instanceType, arch string) (ImageCandidate, error) {
		if options.ImageID != "" {
			return client.describeImage(ctx, cvmClient, options.ImageID, instanceType)
		}
		return client.pickImage(ctx, cvmClient, instanceType, arch)
	})
}

func regionCandidates(region string, options ScanOptions, items []*cvm.InstanceTypeQuotaItem, lookup func(string, string) (ImageCandidate, error)) ([]Candidate, error) {
	var candidates []Candidate
	type imageKey struct{ instanceType, arch string }
	imageCache := make(map[imageKey]ImageCandidate)
	imageFailures := map[string]error{}
	for _, item := range items {
		if !isSellableSpot(item) {
			continue
		}
		zone := value(item.Zone)
		instanceType := value(item.InstanceType)
		if options.Zone != "" && zone != options.Zone {
			continue
		}
		if options.InstanceType != "" && instanceType != options.InstanceType {
			continue
		}
		if item.Price == nil || value(item.Price.ChargeUnit) != "HOUR" {
			continue
		}
		hourly := value(item.Price.UnitPriceDiscount)
		if hourly <= 0 || options.MaxHourly > 0 && hourly > options.MaxHourly {
			continue
		}

		arch := InferArch(value(item.CpuType))
		key := imageKey{instanceType, arch}
		image, cached := imageCache[key]
		if !cached {
			var err error
			image, err = lookup(instanceType, arch)
			if err != nil {
				imageFailures[instanceType] = err
				continue
			}
			imageCache[key] = image
		}
		if options.ImageID != "" && !ImageCompatible(image, instanceType, arch) {
			imageFailures[instanceType] = &ImageIncompatibleError{
				ImageID: options.ImageID,
				Reason:  fmt.Sprintf("镜像与机型 %s 不兼容", instanceType),
			}
			continue
		}
		if image.ID == "" {
			continue
		}

		candidates = append(candidates, Candidate{
			Region:       region,
			Zone:         zone,
			InstanceType: instanceType,
			CPU:          value(item.Cpu),
			MemoryGB:     value(item.Memory),
			Arch:         arch,
			CPUKind:      value(item.CpuType),
			ImageID:      image.ID,
			ImageName:    image.Name,
			Hourly:       hourly,
			Stock:        value(item.StatusCategory),
		})
	}
	if len(candidates) == 0 && len(imageFailures) > 0 {
		keys := make([]string, 0, len(imageFailures))
		for key := range imageFailures {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if options.ImageID != "" && allImageIncompatible(imageFailures) {
			return nil, &ImageIncompatibleError{
				ImageID: options.ImageID,
				Region:  region,
				Reason:  imageFailures[keys[0]].Error(),
			}
		}
		return nil, fmt.Errorf("无法查询机型镜像：%s: %w", keys[0], imageFailures[keys[0]])
	}
	return candidates, nil
}

func allImageIncompatible(failures map[string]error) bool {
	if len(failures) == 0 {
		return false
	}
	for _, failure := range failures {
		if !IsImageIncompatible(failure) {
			return false
		}
	}
	return true
}

func isSellableSpot(item *cvm.InstanceTypeQuotaItem) bool {
	if item == nil || value(item.Status) != "SELL" || value(item.InstanceChargeType) != SpotChargeType {
		return false
	}
	_, stocked := StockOrder[value(item.StatusCategory)]
	return stocked && value(item.Gpu) <= 0 && value(item.GpuCount) <= 0 && value(item.Fpga) <= 0
}

func (client *TencentClient) describeImage(
	ctx context.Context,
	cvmClient *cvm.Client,
	imageID string,
	instanceType string,
) (ImageCandidate, error) {
	request := cvm.NewDescribeImagesRequest()
	request.ImageIds = common.StringPtrs([]string{imageID})
	request.InstanceType = common.StringPtr(instanceType)
	response, err := cvmClient.DescribeImagesWithContext(ctx, request)
	if err != nil {
		return ImageCandidate{}, err
	}
	for _, item := range response.Response.ImageSet {
		if item == nil || value(item.ImageId) != imageID {
			continue
		}
		image := toImage(item)
		if image.State != "NORMAL" {
			return ImageCandidate{}, &ImageIncompatibleError{
				ImageID: imageID,
				Reason:  "镜像状态为 " + image.State,
			}
		}
		return image, nil
	}
	return ImageCandidate{}, &ImageIncompatibleError{
		ImageID: imageID,
		Reason:  fmt.Sprintf("镜像与机型 %s 不兼容或不存在", instanceType),
	}
}

func (client *TencentClient) pickImage(
	ctx context.Context,
	cvmClient *cvm.Client,
	instanceType string,
	arch string,
) (ImageCandidate, error) {
	imageType := cvm.Filter{
		Name:   common.StringPtr("image-type"),
		Values: common.StringPtrs([]string{"PUBLIC_IMAGE"}),
	}
	platform := cvm.Filter{
		Name:   common.StringPtr("platform"),
		Values: common.StringPtrs([]string{"Ubuntu"}),
	}
	arch = NormalizeArch(arch)
	var collected []ImageCandidate
	offset := uint64(0)
	request := cvm.NewDescribeImagesRequest()
	request.Filters = []*cvm.Filter{&imageType, &platform}
	request.InstanceType = common.StringPtr(instanceType)
	request.Limit = common.Uint64Ptr(imagePageSize)
	seen := map[string]bool{}
	for {
		request.Offset = common.Uint64Ptr(offset)
		response, err := cvmClient.DescribeImagesWithContext(ctx, request)
		if err != nil {
			return ImageCandidate{}, err
		}
		added := 0
		for _, item := range response.Response.ImageSet {
			image := toImage(item)
			if image.ID == "" || seen[image.ID] {
				continue
			}
			seen[image.ID] = true
			added++
			if arch != "" && image.Architecture != "" && image.Architecture != arch {
				continue
			}
			collected = append(collected, image)
		}
		total := uint64(value(response.Response.TotalCount))
		offset += uint64(len(response.Response.ImageSet))
		if len(response.Response.ImageSet) == 0 || added == 0 || offset >= total {
			break
		}
	}
	image, ok := ChooseImage(collected)
	if !ok {
		return ImageCandidate{}, fmt.Errorf("机型 %s 没有兼容的官方 Ubuntu 镜像", instanceType)
	}
	return image, nil
}

func toImage(item *cvm.Image) ImageCandidate {
	if item == nil {
		return ImageCandidate{}
	}
	return ImageCandidate{
		ID:           value(item.ImageId),
		Name:         value(item.ImageName),
		OSName:       value(item.OsName),
		Architecture: NormalizeArch(value(item.Architecture)),
		State:        value(item.ImageState),
		Source:       value(item.ImageSource),
		Type:         value(item.ImageType),
		Deprecated:   item.ImageDeprecated != nil && *item.ImageDeprecated,
	}
}

func (client *TencentClient) DescribeInstance(ctx context.Context, region, instanceID string) (*RemoteInstance, error) {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := cvm.NewDescribeInstancesRequest()
	request.InstanceIds = common.StringPtrs([]string{instanceID})
	response, err := cvmClient.DescribeInstancesWithContext(ctx, request)
	if err != nil {
		if isNotFoundError(err) {
			return nil, ErrInstanceNotFound
		}
		return nil, err
	}
	return selectInstance(response.Response.InstanceSet, instanceID)
}

// selectInstance 从 DescribeInstances 的返回集合里取出目标实例。
// 集合为空、条目为 nil 或没有匹配 instanceID 时返回 ErrInstanceUnconfirmed：
// 这次响应没有给出该实例的状态，调用方不能把它当成实例已不存在。
func selectInstance(set []*cvm.Instance, instanceID string) (*RemoteInstance, error) {
	for _, item := range set {
		if item == nil {
			continue
		}
		if item.InstanceId == nil || *item.InstanceId != instanceID {
			continue
		}
		instance := &RemoteInstance{
			ID:    value(item.InstanceId),
			State: value(item.InstanceState),
			Name:  value(item.InstanceName),
		}
		instance.Tags = tagMap(item.Tags)
		instance.RunID = instance.Tags["TCTRunID"]
		instance.ManagedBy = instance.Tags["ManagedBy"]
		if len(item.PublicIpAddresses) > 0 {
			instance.IP = value(item.PublicIpAddresses[0])
		}
		return instance, nil
	}
	return nil, ErrInstanceUnconfirmed
}

// terminationConfirmed 判断一次查询结果能否证明实例已经终止。
// 只有云 API 明确报告实例不存在，或返回的实例状态是 TERMINATED 才算终止成功；
// ErrInstanceUnconfirmed、意外的 nil 实例和仍在运行的状态都返回 false。
func terminationConfirmed(instance *RemoteInstance, err error) (bool, error) {
	if err != nil {
		if errors.Is(err, ErrInstanceNotFound) {
			return true, nil
		}
		return false, err
	}
	if instance == nil {
		return false, ErrInstanceUnconfirmed
	}
	return instance.State == "TERMINATED", nil
}

func (client *TencentClient) FindInstancesByRunID(ctx context.Context, region, runID string) ([]RemoteInstance, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, fmt.Errorf("TCT RunID 不能为空")
	}
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := cvm.NewDescribeInstancesRequest()
	request.Filters = []*cvm.Filter{{
		Name:   common.StringPtr("tag:" + runIDTagKey),
		Values: common.StringPtrs([]string{runID}),
	}}
	response, err := cvmClient.DescribeInstancesWithContext(ctx, request)
	if err != nil {
		return nil, err
	}
	instances := make([]RemoteInstance, 0, len(response.Response.InstanceSet))
	for _, item := range response.Response.InstanceSet {
		if item == nil || item.InstanceId == nil || *item.InstanceId == "" {
			continue
		}
		instance := RemoteInstance{
			ID:    value(item.InstanceId),
			State: value(item.InstanceState),
		}
		if len(item.PublicIpAddresses) > 0 {
			instance.IP = value(item.PublicIpAddresses[0])
		}
		instances = append(instances, instance)
	}
	return instances, nil
}

// ListInstances 返回地域内全部带 ManagedBy=tct 标签的实例。
func (client *TencentClient) ListInstances(ctx context.Context, region string) ([]RemoteInstance, error) {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := cvm.NewDescribeInstancesRequest()
	request.Filters = []*cvm.Filter{{
		Name:   common.StringPtr("tag:ManagedBy"),
		Values: common.StringPtrs([]string{"tct"}),
	}}
	request.Limit = common.Int64Ptr(100)
	instances := make([]RemoteInstance, 0)
	offset := int64(0)
	for {
		request.Offset = common.Int64Ptr(offset)
		response, err := cvmClient.DescribeInstancesWithContext(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, item := range response.Response.InstanceSet {
			if item == nil || item.InstanceId == nil || *item.InstanceId == "" {
				continue
			}
			instance := RemoteInstance{
				ID:    value(item.InstanceId),
				State: value(item.InstanceState),
				Name:  value(item.InstanceName),
			}
			instance.Tags = tagMap(item.Tags)
			instance.RunID = instance.Tags["TCTRunID"]
			instance.ManagedBy = instance.Tags["ManagedBy"]
			if len(item.PublicIpAddresses) > 0 {
				instance.IP = value(item.PublicIpAddresses[0])
			}
			instances = append(instances, instance)
		}
		total := int64(0)
		if response.Response.TotalCount != nil {
			total = *response.Response.TotalCount
		}
		offset += int64(len(response.Response.InstanceSet))
		if len(response.Response.InstanceSet) == 0 || offset >= total {
			break
		}
	}
	return instances, nil
}

func (client *TencentClient) CreateSecurityGroup(
	ctx context.Context,
	region string,
	sourceCIDR string,
	name string,
	sshPort int,
) (string, error) {
	vpcClient, err := client.vpc(region)
	if err != nil {
		return "", err
	}
	if sshPort < 1 || sshPort > 65535 {
		return "", fmt.Errorf("SSH 端口无效：%d", sshPort)
	}
	cidr := normalizeIPv4Source(sourceCIDR)
	request := vpc.NewCreateSecurityGroupWithPoliciesRequest()
	request.GroupName = common.StringPtr(name)
	request.GroupDescription = common.StringPtr("TempCloudTunnel local SOCKS5 proxy")
	ingress := vpc.SecurityGroupPolicy{
		PolicyIndex:       common.Int64Ptr(0),
		Protocol:          common.StringPtr("TCP"),
		Port:              common.StringPtr(strconv.Itoa(sshPort)),
		CidrBlock:         common.StringPtr(cidr),
		Action:            common.StringPtr("ACCEPT"),
		PolicyDescription: common.StringPtr("TempCloudTunnel SSH"),
	}
	egress := vpc.SecurityGroupPolicy{
		PolicyIndex:       common.Int64Ptr(0),
		Protocol:          common.StringPtr("ALL"),
		Port:              common.StringPtr("all"),
		CidrBlock:         common.StringPtr("0.0.0.0/0"),
		Action:            common.StringPtr("ACCEPT"),
		PolicyDescription: common.StringPtr("TempCloudTunnel outbound"),
	}
	request.SecurityGroupPolicySet = &vpc.SecurityGroupPolicySet{
		Ingress: []*vpc.SecurityGroupPolicy{&ingress},
		Egress:  []*vpc.SecurityGroupPolicy{&egress},
	}
	response, err := vpcClient.CreateSecurityGroupWithPoliciesWithContext(ctx, request)
	if err != nil {
		return "", err
	}
	if response.Response.SecurityGroup == nil || response.Response.SecurityGroup.SecurityGroupId == nil {
		return "", fmt.Errorf("腾讯云创建安全组后没有返回 ID")
	}
	return *response.Response.SecurityGroup.SecurityGroupId, nil
}

func (client *TencentClient) DeleteSecurityGroup(ctx context.Context, region, groupID string) error {
	vpcClient, err := client.vpc(region)
	if err != nil {
		return err
	}
	request := vpc.NewDeleteSecurityGroupRequest()
	request.SecurityGroupId = common.StringPtr(groupID)
	_, err = vpcClient.DeleteSecurityGroupWithContext(ctx, request)
	if isNotFoundError(err) {
		return nil
	}
	return err
}

func (client *TencentClient) CreateInstance(ctx context.Context, region string, request CreateRequest) (string, error) {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return "", err
	}
	runRequest := newRunInstancesRequest(request)
	response, err := cvmClient.RunInstancesWithContext(ctx, runRequest)
	if err != nil {
		return "", err
	}
	if len(response.Response.InstanceIdSet) == 0 || response.Response.InstanceIdSet[0] == nil {
		return "", fmt.Errorf("腾讯云创建实例后没有返回实例 ID")
	}
	return *response.Response.InstanceIdSet[0], nil
}

func newRunInstancesRequest(request CreateRequest) *cvm.RunInstancesRequest {
	runRequest := cvm.NewRunInstancesRequest()
	runRequest.InstanceChargeType = common.StringPtr(SpotChargeType)
	runRequest.Placement = &cvm.Placement{Zone: common.StringPtr(request.Zone)}
	runRequest.ImageId = common.StringPtr(request.ImageID)
	runRequest.InstanceType = common.StringPtr(request.InstanceType)
	runRequest.InstanceCount = common.Int64Ptr(1)
	runRequest.InstanceName = common.StringPtr(request.InstanceName)
	runRequest.LoginSettings = &cvm.LoginSettings{Password: common.StringPtr(request.Password)}
	runRequest.SecurityGroupIds = common.StringPtrs([]string{request.SecurityGroupID})
	runRequest.ClientToken = common.StringPtr(request.ClientToken)
	if request.MaxHourly > 0 {
		runRequest.InstanceMarketOptions = &cvm.InstanceMarketOptionsRequest{
			MarketType: common.StringPtr("spot"),
			SpotOptions: &cvm.SpotMarketOptions{
				MaxPrice: common.StringPtr(strconv.FormatFloat(request.MaxHourly, 'f', 6, 64)),
			},
		}
	}
	bandwidth := request.InternetBandwidth
	if bandwidth <= 0 {
		bandwidth = 10
	}
	runRequest.InternetAccessible = &cvm.InternetAccessible{
		InternetChargeType:      common.StringPtr("TRAFFIC_POSTPAID_BY_HOUR"),
		InternetMaxBandwidthOut: common.Int64Ptr(bandwidth),
		PublicIpAssigned:        common.BoolPtr(true),
	}
	runRequest.TagSpecification = []*cvm.TagSpecification{
		{
			ResourceType: common.StringPtr("instance"),
			Tags: []*cvm.Tag{
				{Key: common.StringPtr("ManagedBy"), Value: common.StringPtr("tct")},
				{Key: common.StringPtr("Purpose"), Value: common.StringPtr("socks5")},
				{Key: common.StringPtr(runIDTagKey), Value: common.StringPtr(request.RunID)},
			},
		},
	}
	return runRequest
}

func (client *TencentClient) WaitForInstanceIP(
	ctx context.Context,
	region string,
	instanceID string,
	onState func(string),
) (RemoteInstance, error) {
	return waitForInstanceIP(ctx, region, instanceID, client.DescribeInstance, instanceReadyTimeout, 4*time.Second, onState)
}

// instanceDescriber 是 DescribeInstance 的查询签名，测试可以注入固定结果。
type instanceDescriber func(context.Context, string, string) (*RemoteInstance, error)

// waitForInstanceIP 轮询实例直到拿到公网 IP。
// timeout 与 poll 作为参数传入，测试可以用更短的间隔验证未确认状态的失败路径。
func waitForInstanceIP(
	ctx context.Context,
	region string,
	instanceID string,
	describe instanceDescriber,
	timeout time.Duration,
	poll time.Duration,
	onState func(string),
) (RemoteInstance, error) {
	deadline := time.Now().Add(timeout)
	lastState := ""
	for {
		instance, err := describe(ctx, region, instanceID)
		if errors.Is(err, ErrInstanceNotFound) {
			return RemoteInstance{}, fmt.Errorf("实例 %s 已不存在", instanceID)
		}
		if errors.Is(err, ErrInstanceUnconfirmed) {
			return RemoteInstance{}, fmt.Errorf("无法确认实例 %s 的状态，云 API 没有返回实例记录：%w", instanceID, err)
		}
		if err != nil {
			return RemoteInstance{}, err
		}
		if instance == nil {
			return RemoteInstance{}, fmt.Errorf("无法确认实例 %s 的状态，查询结果为 nil：%w", instanceID, ErrInstanceUnconfirmed)
		}
		if instance.State != lastState {
			lastState = instance.State
			if onState != nil {
				onState(lastState)
			}
		}
		if instance.State == "RUNNING" && instance.IP != "" {
			return *instance, nil
		}
		switch instance.State {
		case "LAUNCH_FAILED", "STOPPED", "SHUTDOWN", "TERMINATING", "TERMINATED":
			return RemoteInstance{}, fmt.Errorf("实例 %s 在等待公网 IP 时进入 %s 状态", instanceID, instance.State)
		}
		if time.Now().After(deadline) {
			return RemoteInstance{}, fmt.Errorf("实例 %s 在 %s 内未获得公网 IP，最后状态 %s", instanceID, timeout, lastState)
		}
		select {
		case <-ctx.Done():
			return RemoteInstance{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func (client *TencentClient) TerminateInstance(ctx context.Context, region, instanceID string) error {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return err
	}
	request := cvm.NewTerminateInstancesRequest()
	request.InstanceIds = common.StringPtrs([]string{instanceID})
	_, err = cvmClient.TerminateInstancesWithContext(ctx, request)
	if isNotFoundError(err) {
		return nil
	}
	return err
}

func (client *TencentClient) WaitForTerminated(ctx context.Context, region, instanceID string) error {
	return waitForTermination(ctx, region, instanceID, client.DescribeInstance, resourceCleanupTimeout, 2*time.Second)
}

// waitForTermination 轮询实例直到确认终止。
// 只有 terminationConfirmed 判定成功才返回 nil，其余状态继续轮询到超时。
func waitForTermination(
	ctx context.Context,
	region string,
	instanceID string,
	describe instanceDescriber,
	timeout time.Duration,
	poll time.Duration,
) error {
	deadline := time.Now().Add(timeout)
	for {
		instance, err := describe(ctx, region, instanceID)
		confirmed, confirmErr := terminationConfirmed(instance, err)
		if confirmed {
			return nil
		}
		if confirmErr != nil {
			return fmt.Errorf("无法确认实例 %s 的终止状态：%w", instanceID, confirmErr)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("实例 %s 在 %s 内未终止", instanceID, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var sdkError *tcerr.TencentCloudSDKError
	if errors.As(err, &sdkError) {
		code := sdkError.Code
		if strings.HasPrefix(code, "AuthFailure.") {
			return false
		}
		switch code {
		case "InvalidInstanceId.NotFound",
			"InvalidSecurityGroupId.NotFound",
			"InvalidSecurityGroupID.NotFound":
			return true
		}
	}
	return false
}

func normalizeIPv4Source(source string) string {
	source = strings.TrimSpace(source)
	if strings.Contains(source, "/") {
		return source
	}
	return source + "/32"
}

func value[Value any](input *Value) Value {
	if input == nil {
		var zero Value
		return zero
	}
	return *input
}

func tagMap(tags []*cvm.Tag) map[string]string {
	result := make(map[string]string, len(tags))
	for _, tag := range tags {
		if tag == nil || tag.Key == nil {
			continue
		}
		result[value(tag.Key)] = value(tag.Value)
	}
	return result
}
