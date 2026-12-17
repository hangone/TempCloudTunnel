package cloud

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
	vpc "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/vpc/v20170312"
)

const (
	imagePageSize            = 100
	instancePageSize         = 100
	maxImagePages            = 100
	maxInstancePages         = 100
	instanceReadyTimeout     = 5 * time.Minute
	instanceNotFoundGrace    = 60 * time.Second
	resourceCleanupTimeout   = 2 * time.Minute
	runIDTagKey              = "TCTRunID"
	networkRetryCount        = 3
	rateLimitExceededRetries = 3
)

type TencentClient struct {
	credential  *common.Credential
	mu          sync.Mutex
	cvmClients  map[string]*cvm.Client
	vpcClients  map[string]*vpc.Client
	cvmEndpoint string
	vpcEndpoint string
	httpScheme  string
}

func NewTencentClient(credentials Credentials) (*TencentClient, error) {
	secretID := strings.TrimSpace(credentials.SecretID)
	secretKey := strings.TrimSpace(credentials.SecretKey)
	token := strings.TrimSpace(credentials.Token)
	if secretID == "" || secretKey == "" {
		return nil, fmt.Errorf("腾讯云 SecretId 和 SecretKey 必须同时提供")
	}
	credential := common.NewCredential(secretID, secretKey)
	if token != "" {
		credential = common.NewTokenCredential(secretID, secretKey, token)
	}
	return &TencentClient{
		credential: credential,
		cvmClients: make(map[string]*cvm.Client),
		vpcClients: make(map[string]*vpc.Client),
	}, nil
}

func newCVMProfile() *profile.ClientProfile {
	httpProfile := profile.NewHttpProfile()
	httpProfile.Endpoint = "cvm.tencentcloudapi.com"
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile = httpProfile
	clientProfile.Language = "zh-CN"
	clientProfile.NetworkFailureMaxRetries = networkRetryCount
	clientProfile.RateLimitExceededMaxRetries = rateLimitExceededRetries
	return clientProfile
}

func newVPCProfile() *profile.ClientProfile {
	httpProfile := profile.NewHttpProfile()
	httpProfile.Endpoint = "vpc.tencentcloudapi.com"
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile = httpProfile
	clientProfile.Language = "zh-CN"
	clientProfile.NetworkFailureMaxRetries = networkRetryCount
	clientProfile.RateLimitExceededMaxRetries = rateLimitExceededRetries
	return clientProfile
}

func (client *TencentClient) cvm(region string) (*cvm.Client, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if existing := client.cvmClients[region]; existing != nil {
		return existing, nil
	}
	clientProfile := newCVMProfile()
	if client.cvmEndpoint != "" {
		clientProfile.HttpProfile.Endpoint = client.cvmEndpoint
	}
	if client.httpScheme != "" {
		clientProfile.HttpProfile.Scheme = client.httpScheme
	}
	cvmClient, err := cvm.NewClient(client.credential, region, clientProfile)
	if err != nil {
		return nil, err
	}
	if client.cvmClients == nil {
		client.cvmClients = make(map[string]*cvm.Client)
	}
	client.cvmClients[region] = cvmClient
	return cvmClient, nil
}

func (client *TencentClient) vpc(region string) (*vpc.Client, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if existing := client.vpcClients[region]; existing != nil {
		return existing, nil
	}
	clientProfile := newVPCProfile()
	if client.vpcEndpoint != "" {
		clientProfile.HttpProfile.Endpoint = client.vpcEndpoint
	}
	if client.httpScheme != "" {
		clientProfile.HttpProfile.Scheme = client.httpScheme
	}
	vpcClient, err := vpc.NewClient(client.credential, region, clientProfile)
	if err != nil {
		return nil, err
	}
	if client.vpcClients == nil {
		client.vpcClients = make(map[string]*vpc.Client)
	}
	client.vpcClients[region] = vpcClient
	return vpcClient, nil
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
	if response == nil || response.Response == nil {
		return nil, fmt.Errorf("腾讯云地域查询返回空响应")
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
	filters := []*cvm.Filter{{
		Name:   common.StringPtr("instance-charge-type"),
		Values: common.StringPtrs([]string{SpotChargeType}),
	}}
	if options.Zone != "" {
		filters = append(filters, &cvm.Filter{
			Name:   common.StringPtr("zone"),
			Values: common.StringPtrs([]string{options.Zone}),
		})
	}
	if options.InstanceType != "" {
		filters = append(filters, &cvm.Filter{
			Name:   common.StringPtr("instance-type"),
			Values: common.StringPtrs([]string{options.InstanceType}),
		})
	}
	request.Filters = filters
	response, err := cvmClient.DescribeZoneInstanceConfigInfosWithContext(ctx, request)
	if err != nil {
		return nil, err
	}
	if response == nil || response.Response == nil {
		return nil, fmt.Errorf("腾讯云机型配置查询返回空响应")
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
	imageFailureCache := make(map[imageKey]error)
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
		if item.Price == nil {
			continue
		}
		chargeUnit := value(item.Price.ChargeUnit)
		if chargeUnit != "" && chargeUnit != "HOUR" {
			continue
		}
		hourly := value(item.Price.UnitPriceDiscount)
		if hourly <= 0 {
			hourly = value(item.Price.UnitPrice)
		}
		if hourly <= 0 || options.MaxHourly > 0 && hourly > options.MaxHourly {
			continue
		}

		arch := InferArch(value(item.CpuType))
		key := imageKey{instanceType, arch}
		if options.ImageID == "" && arch == "" {
			imageFailures[instanceType] = fmt.Errorf("无法推断机型 %s 的 CPU 架构，请使用 --image-id 指定镜像", instanceType)
			continue
		}
		if failure, failed := imageFailureCache[key]; failed {
			imageFailures[instanceType] = failure
			continue
		}
		image, cached := imageCache[key]
		if !cached {
			var err error
			image, err = lookup(instanceType, arch)
			if err != nil {
				imageFailureCache[key] = err
				imageFailures[instanceType] = err
				continue
			}
			imageCache[key] = image
		}
		effectiveArch := NormalizeArch(arch)
		if options.ImageID != "" && effectiveArch == "" {
			effectiveArch = NormalizeArch(image.Architecture)
		}
		if !ImageCompatible(image, instanceType, effectiveArch) {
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
			Arch:         effectiveArch,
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
	if item == nil || value(item.InstanceChargeType) != SpotChargeType {
		return false
	}
	if !strings.EqualFold(value(item.Status), "SELL") || strings.EqualFold(value(item.StatusCategory), "WithoutStock") {
		return false
	}
	return value(item.Gpu) <= 0 && value(item.GpuCount) <= 0 && value(item.Fpga) <= 0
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
	if response == nil || response.Response == nil {
		return ImageCandidate{}, fmt.Errorf("腾讯云镜像查询返回空响应")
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
	arch = NormalizeArch(arch)
	if arch == "" {
		return ImageCandidate{}, fmt.Errorf("无法推断机型 %s 的 CPU 架构，请使用 --image-id 指定镜像", instanceType)
	}
	request := newUbuntuImageRequest(instanceType)
	return pickImageWithFetcher(ctx, request, instanceType, arch, func(ctx context.Context, request *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error) {
		return cvmClient.DescribeImagesWithContext(ctx, request)
	})
}

type imagePageFetcher func(context.Context, *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error)

func newUbuntuImageRequest(instanceType string) *cvm.DescribeImagesRequest {
	imageType := cvm.Filter{
		Name:   common.StringPtr("image-type"),
		Values: common.StringPtrs([]string{"PUBLIC_IMAGE"}),
	}
	platform := cvm.Filter{
		Name:   common.StringPtr("platform"),
		Values: common.StringPtrs([]string{"Ubuntu"}),
	}
	request := cvm.NewDescribeImagesRequest()
	request.Filters = []*cvm.Filter{&imageType, &platform}
	request.InstanceType = common.StringPtr(instanceType)
	request.Limit = common.Uint64Ptr(imagePageSize)
	return request
}

func pickImageWithFetcher(
	ctx context.Context,
	request *cvm.DescribeImagesRequest,
	instanceType string,
	arch string,
	fetch imagePageFetcher,
) (ImageCandidate, error) {
	arch = NormalizeArch(arch)
	if arch == "" {
		return ImageCandidate{}, fmt.Errorf("无法推断机型 %s 的 CPU 架构，请使用 --image-id 指定镜像", instanceType)
	}
	var collected []ImageCandidate
	seen := map[string]bool{}
	offset := uint64(0)
	for page := 0; page < maxImagePages; page++ {
		if err := ctx.Err(); err != nil {
			return ImageCandidate{}, err
		}
		request.Offset = common.Uint64Ptr(offset)
		response, err := fetch(ctx, request)
		if err != nil {
			return ImageCandidate{}, err
		}
		if response == nil || response.Response == nil {
			return ImageCandidate{}, fmt.Errorf("腾讯云查询镜像返回空响应")
		}
		set := response.Response.ImageSet
		for _, item := range set {
			image := toImage(item)
			if image.ID == "" || seen[image.ID] {
				continue
			}
			seen[image.ID] = true
			if image.Architecture != arch {
				continue
			}
			collected = append(collected, image)
		}
		pageSize := len(set)
		offset += uint64(pageSize)
		if response.Response.TotalCount != nil && offset >= uint64(*response.Response.TotalCount) {
			break
		}
		if pageSize == 0 || pageSize < imagePageSize {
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
		if isResponseParseError(err) {
			return nil, fmt.Errorf("无法确认实例 %s 的状态，解析响应失败：%w：%w", instanceID, ErrInstanceUnconfirmed, err)
		}
		return nil, err
	}
	return selectInstanceResponse(response, instanceID)
}

func selectInstanceResponse(response *cvm.DescribeInstancesResponse, instanceID string) (*RemoteInstance, error) {
	if response == nil || response.Response == nil {
		return nil, ErrInstanceUnconfirmed
	}
	if response.Response.TotalCount != nil && *response.Response.TotalCount == 0 {
		return nil, ErrInstanceNotFound
	}
	return selectInstance(response.Response.InstanceSet, instanceID)
}

// selectInstance 从 DescribeInstances 的返回集合里取出目标实例。
// 成功响应中没有匹配记录时返回 ErrInstanceNotFound。
func selectInstance(set []*cvm.Instance, instanceID string) (*RemoteInstance, error) {
	for _, item := range set {
		if item == nil || item.InstanceId == nil || *item.InstanceId != instanceID {
			continue
		}
		instance := toRemoteInstance(item)
		return &instance, nil
	}
	return nil, ErrInstanceNotFound
}

func toRemoteInstance(item *cvm.Instance) RemoteInstance {
	if item == nil {
		return RemoteInstance{}
	}
	instance := RemoteInstance{
		ID:                    value(item.InstanceId),
		State:                 value(item.InstanceState),
		Name:                  value(item.InstanceName),
		InstanceType:          value(item.InstanceType),
		InstanceChargeType:    value(item.InstanceChargeType),
		RestrictState:         value(item.RestrictState),
		DisableApiTermination: value(item.DisableApiTermination),
		LatestOperation:       value(item.LatestOperation),
		LatestOperationState:  value(item.LatestOperationState),
		SecurityGroupIds:      stringPtrValues(item.SecurityGroupIds),
		IPv6Addresses:         stringPtrValues(item.IPv6Addresses),
		Tags:                  tagMap(item.Tags),
	}
	if item.Placement != nil {
		instance.Zone = value(item.Placement.Zone)
	}
	for _, address := range item.PublicIpAddresses {
		if address != nil && *address != "" {
			instance.IP = *address
			break
		}
	}
	instance.RunID = instance.Tags["TCTRunID"]
	instance.ManagedBy = instance.Tags["ManagedBy"]
	return instance
}

func stringPtrValues(inputs []*string) []string {
	if len(inputs) == 0 {
		return nil
	}
	values := make([]string, 0, len(inputs))
	for _, input := range inputs {
		if input == nil || *input == "" {
			continue
		}
		values = append(values, *input)
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

// terminationConfirmed 判断一次查询结果能否证明实例已经终止。
// 云 API 明确报告实例不存在，或返回的状态是 TERMINATED、LAUNCH_FAILED 时算终止成功；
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
	return instance.State == "TERMINATED" || instance.State == "LAUNCH_FAILED", nil
}

type instancePageFetcher func(context.Context, *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error)

func listInstancesPaged(
	ctx context.Context,
	request *cvm.DescribeInstancesRequest,
	fetch instancePageFetcher,
) ([]RemoteInstance, error) {
	request.Limit = common.Int64Ptr(instancePageSize)
	instances := make([]RemoteInstance, 0)
	offset := int64(0)
	for page := 0; page < maxInstancePages; page++ {
		request.Offset = common.Int64Ptr(offset)
		response, err := fetch(ctx, request)
		if err != nil {
			return nil, err
		}
		if response == nil || response.Response == nil {
			return nil, ErrInstanceUnconfirmed
		}
		set := response.Response.InstanceSet
		for _, item := range set {
			if item == nil || item.InstanceId == nil || *item.InstanceId == "" {
				continue
			}
			instances = append(instances, toRemoteInstance(item))
		}
		pageSize := int64(len(set))
		offset += pageSize
		if response.Response.TotalCount != nil && offset >= *response.Response.TotalCount {
			break
		}
		if pageSize == 0 || pageSize < instancePageSize {
			break
		}
	}
	return instances, nil
}

func (client *TencentClient) FindInstancesByRunID(ctx context.Context, region, runID string) ([]RemoteInstance, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, fmt.Errorf("TCT RunID 不能为空")
	}
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := newFindInstancesRequest(runID)
	return listInstancesPaged(ctx, request, func(ctx context.Context, request *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		return cvmClient.DescribeInstancesWithContext(ctx, request)
	})
}

func newFindInstancesRequest(runID string) *cvm.DescribeInstancesRequest {
	request := cvm.NewDescribeInstancesRequest()
	request.Filters = []*cvm.Filter{{
		Name:   common.StringPtr("tag:" + runIDTagKey),
		Values: common.StringPtrs([]string{runID}),
	}}
	return request
}

// ListInstances 返回地域内全部带 ManagedBy=tct 标签的实例。
func (client *TencentClient) ListInstances(ctx context.Context, region string) ([]RemoteInstance, error) {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return nil, err
	}
	request := newListInstancesRequest()
	return listInstancesPaged(ctx, request, func(ctx context.Context, request *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		return cvmClient.DescribeInstancesWithContext(ctx, request)
	})
}

func newListInstancesRequest() *cvm.DescribeInstancesRequest {
	request := cvm.NewDescribeInstancesRequest()
	request.Filters = []*cvm.Filter{{
		Name:   common.StringPtr("tag:ManagedBy"),
		Values: common.StringPtrs([]string{"tct"}),
	}}
	return request
}

func (client *TencentClient) CreateSecurityGroup(
	ctx context.Context,
	region string,
	sourceCIDR string,
	name string,
	sshPort int,
	runID string,
) (string, error) {
	if sshPort < 1 || sshPort > 65535 {
		return "", fmt.Errorf("SSH 端口无效：%d", sshPort)
	}
	cidr, err := normalizeIPv4Source(sourceCIDR)
	if err != nil {
		return "", err
	}
	vpcClient, err := client.vpc(region)
	if err != nil {
		return "", err
	}
	request := newSecurityGroupRequest(name, cidr, sshPort, runID)
	response, err := vpcClient.CreateSecurityGroupWithPoliciesWithContext(ctx, request)
	if err != nil {
		return "", err
	}
	if response == nil || response.Response == nil ||
		response.Response.SecurityGroup == nil || response.Response.SecurityGroup.SecurityGroupId == nil ||
		*response.Response.SecurityGroup.SecurityGroupId == "" {
		return "", fmt.Errorf("腾讯云创建安全组后没有返回 ID")
	}
	return *response.Response.SecurityGroup.SecurityGroupId, nil
}

func newSecurityGroupRequest(name string, cidr string, sshPort int, runID string) *vpc.CreateSecurityGroupWithPoliciesRequest {
	request := vpc.NewCreateSecurityGroupWithPoliciesRequest()
	request.GroupName = common.StringPtr(name)
	request.GroupDescription = common.StringPtr("TempCloudTunnel local SOCKS5 proxy")
	request.Tags = []*vpc.Tag{
		{Key: common.StringPtr("ManagedBy"), Value: common.StringPtr("tct")},
		{Key: common.StringPtr("Purpose"), Value: common.StringPtr("socks5")},
		{Key: common.StringPtr(runIDTagKey), Value: common.StringPtr(runID)},
	}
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
	return request
}

func (client *TencentClient) DeleteSecurityGroup(ctx context.Context, region, groupID string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return errors.New("安全组 ID 不能为空")
	}
	vpcClient, err := client.vpc(region)
	if err != nil {
		return err
	}
	request := vpc.NewDeleteSecurityGroupRequest()
	request.SecurityGroupId = common.StringPtr(groupID)
	_, err = vpcClient.DeleteSecurityGroupWithContext(ctx, request)
	return classifyDeleteSecurityGroupError(groupID, err)
}

func classifyDeleteSecurityGroupError(groupID string, err error) error {
	if err == nil {
		return nil
	}
	if isSecurityGroupNotFoundError(err) {
		return nil
	}
	if isSecurityGroupInUseError(err) {
		return fmt.Errorf("安全组 %s 正在使用，无法删除：%w：%w", groupID, ErrSecurityGroupInUse, err)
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
	if response == nil || response.Response == nil ||
		len(response.Response.InstanceIdSet) == 0 || response.Response.InstanceIdSet[0] == nil {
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
	return waitForInstanceIPWithGrace(ctx, region, instanceID, client.DescribeInstance, instanceReadyTimeout, 4*time.Second, instanceNotFoundGrace, onState)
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
	return waitForInstanceIPWithGrace(ctx, region, instanceID, describe, timeout, poll, instanceNotFoundGrace, onState)
}

func waitForInstanceIPWithGrace(
	ctx context.Context,
	region string,
	instanceID string,
	describe instanceDescriber,
	timeout time.Duration,
	poll time.Duration,
	notFoundGrace time.Duration,
	onState func(string),
) (RemoteInstance, error) {
	started := time.Now()
	deadline, waitLimit, contextDeadline := waitDeadline(ctx, timeout)
	graceDeadline := started.Add(notFoundGrace)
	lastState := ""
	var lastErr error
	timer := time.NewTimer(poll)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return RemoteInstance{}, instanceIPContextError(err, instanceID, waitLimit, lastState, lastErr)
		}
		instance, err := describe(ctx, region, instanceID)
		if err != nil {
			if errors.Is(err, ErrInstanceNotFound) {
				if !time.Now().Before(graceDeadline) {
					return RemoteInstance{}, fmt.Errorf("实例 %s 已不存在：%w", instanceID, err)
				}
				lastErr = err
			} else if errors.Is(err, ErrInstanceUnconfirmed) || IsRetryableError(err) {
				lastErr = err
			} else {
				return RemoteInstance{}, err
			}
		} else if instance == nil {
			lastErr = fmt.Errorf("无法确认实例 %s 的状态，查询结果为 nil：%w", instanceID, ErrInstanceUnconfirmed)
		} else {
			lastErr = nil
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
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return RemoteInstance{}, instanceIPContextError(ctxErr, instanceID, waitLimit, lastState, lastErr)
		}
		if !time.Now().Before(deadline) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return RemoteInstance{}, instanceIPContextError(ctxErr, instanceID, waitLimit, lastState, lastErr)
			}
			var cause error
			if contextDeadline {
				cause = context.DeadlineExceeded
			}
			return RemoteInstance{}, instanceIPTimeoutError(instanceID, waitLimit, lastState, lastErr, cause)
		}
		resetTimer(timer, poll)
		select {
		case <-ctx.Done():
			return RemoteInstance{}, instanceIPContextError(ctx.Err(), instanceID, waitLimit, lastState, lastErr)
		case <-timer.C:
		}
	}
}

func waitDeadline(ctx context.Context, timeout time.Duration) (time.Time, time.Duration, bool) {
	deadline := time.Now().Add(timeout)
	waitLimit := timeout
	fromContext := false
	if contextDeadline, ok := ctx.Deadline(); ok && !contextDeadline.After(deadline) {
		deadline = contextDeadline
		waitLimit = time.Until(contextDeadline)
		if waitLimit < 0 {
			waitLimit = 0
		}
		fromContext = true
	}
	return deadline, waitLimit, fromContext
}

func resetTimer(timer *time.Timer, duration time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(duration)
}

func instanceIPTimeoutError(
	instanceID string,
	waitLimit time.Duration,
	lastState string,
	lastErr error,
	cause error,
) error {
	message := fmt.Sprintf(
		"实例 %s 在 %s 内未获得公网 IP，最后状态 %s",
		instanceID,
		waitLimit.Round(time.Millisecond),
		lastState,
	)
	switch {
	case cause != nil && lastErr != nil:
		return fmt.Errorf("%s：%w，最后错误：%w", message, cause, lastErr)
	case cause != nil:
		return fmt.Errorf("%s：%w", message, cause)
	case lastErr != nil:
		return fmt.Errorf("%s：%w", message, lastErr)
	default:
		return errors.New(message)
	}
}

func instanceIPContextError(
	err error,
	instanceID string,
	waitLimit time.Duration,
	lastState string,
	lastErr error,
) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return instanceIPTimeoutError(instanceID, waitLimit, lastState, lastErr, err)
	}
	return err
}

func (client *TencentClient) TerminateInstance(ctx context.Context, region, instanceID string) error {
	cvmClient, err := client.cvm(region)
	if err != nil {
		return err
	}
	request := cvm.NewTerminateInstancesRequest()
	request.InstanceIds = common.StringPtrs([]string{instanceID})
	_, err = cvmClient.TerminateInstancesWithContext(ctx, request)
	return classifyTerminateError(instanceID, err)
}

func classifyTerminateError(instanceID string, err error) error {
	if err == nil || isNotFoundError(err) {
		return nil
	}
	if code, ok := sdkErrorCode(err); ok {
		switch code {
		case "UnsupportedOperation.InstanceStateTerminated",
			"UnsupportedOperation.InstanceStateTerminating":
			return nil
		case "UnsupportedOperation.InstanceStatePending":
			return fmt.Errorf("实例 %s 正在创建，终止请求待重试：%w：%w", instanceID, ErrInstanceTerminationPending, err)
		case "UnsupportedOperation.InstancesProtected":
			return fmt.Errorf("实例 %s 已开启销毁保护，无法终止：%w：%w", instanceID, ErrInstanceProtected, err)
		}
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
	deadline, waitLimit, contextDeadline := waitDeadline(ctx, timeout)
	lastState := ""
	var lastErr error
	timer := time.NewTimer(poll)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return terminationContextError(err, instanceID, waitLimit, lastState, lastErr)
		}
		instance, err := describe(ctx, region, instanceID)
		confirmed, confirmErr := terminationConfirmed(instance, err)
		if confirmed {
			return nil
		}
		if confirmErr != nil {
			if errors.Is(confirmErr, ErrInstanceUnconfirmed) || IsRetryableError(confirmErr) {
				lastErr = confirmErr
			} else {
				return confirmErr
			}
		} else {
			lastErr = nil
			if instance != nil {
				lastState = instance.State
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return terminationContextError(ctxErr, instanceID, waitLimit, lastState, lastErr)
		}
		if !time.Now().Before(deadline) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return terminationContextError(ctxErr, instanceID, waitLimit, lastState, lastErr)
			}
			var cause error
			if contextDeadline {
				cause = context.DeadlineExceeded
			}
			return terminationTimeoutError(instanceID, waitLimit, lastState, lastErr, cause)
		}
		resetTimer(timer, poll)
		select {
		case <-ctx.Done():
			return terminationContextError(ctx.Err(), instanceID, waitLimit, lastState, lastErr)
		case <-timer.C:
		}
	}
}

func terminationTimeoutError(
	instanceID string,
	waitLimit time.Duration,
	lastState string,
	lastErr error,
	cause error,
) error {
	message := fmt.Sprintf("实例 %s 在 %s 内未终止", instanceID, waitLimit.Round(time.Millisecond))
	if lastState != "" {
		message += "，最后状态 " + lastState
	}
	switch {
	case cause != nil && lastErr != nil:
		return fmt.Errorf("%s：%w，最后错误：%w", message, cause, lastErr)
	case cause != nil:
		return fmt.Errorf("%s：%w", message, cause)
	case lastErr != nil:
		return fmt.Errorf("%s：%w", message, lastErr)
	default:
		return errors.New(message)
	}
}

func terminationContextError(
	err error,
	instanceID string,
	waitLimit time.Duration,
	lastState string,
	lastErr error,
) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return terminationTimeoutError(instanceID, waitLimit, lastState, lastErr, err)
	}
	return err
}

func isNotFoundError(err error) bool {
	code, ok := sdkErrorCode(err)
	if !ok || strings.HasPrefix(code, "AuthFailure.") {
		return false
	}
	switch code {
	case "InvalidInstanceId.NotFound",
		"ResourceNotFound.InvalidInstanceIdNotFound",
		"InvalidSecurityGroupId.NotFound",
		"InvalidSecurityGroupID.NotFound":
		return true
	}
	return code == "ResourceNotFound" || strings.HasPrefix(code, "ResourceNotFound.")
}

func isSecurityGroupNotFoundError(err error) bool {
	code, ok := sdkErrorCode(err)
	if !ok || strings.HasPrefix(code, "AuthFailure.") {
		return false
	}
	switch code {
	case "InvalidSecurityGroupId.NotFound", "InvalidSecurityGroupID.NotFound", "ResourceNotFound":
		return true
	}
	return strings.HasPrefix(code, "ResourceNotFound.")
}

func isSecurityGroupInUseError(err error) bool {
	code, ok := sdkErrorCode(err)
	return ok && (code == "ResourceInUse" || strings.HasPrefix(code, "ResourceInUse."))
}

func sdkErrorCode(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var sdkError *tcerr.TencentCloudSDKError
	if errors.As(err, &sdkError) && sdkError.Code != "" {
		return sdkError.Code, true
	}
	return "", false
}

func isResponseParseError(err error) bool {
	code, ok := sdkErrorCode(err)
	return ok && code == "ClientError.ParseJsonError"
}

// IsRetryableError 判断云调用错误是否属于限流、网络抖动或资源暂不可用等可重试类别。
func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, ErrSecurityGroupInUse) {
		return true
	}
	if errors.Is(err, ErrInstanceTerminationPending) {
		return true
	}
	if code, ok := sdkErrorCode(err); ok {
		switch {
		case code == "RequestLimitExceeded" || strings.HasPrefix(code, "RequestLimitExceeded."):
			return true
		case code == "ResourceInUse" || strings.HasPrefix(code, "ResourceInUse."):
			return true
		case code == "ClientError.NetworkError",
			code == "ClientError.IOError",
			code == "ClientError.HttpStatusCodeError":
			return true
		case code == "InternalError" || strings.HasPrefix(code, "InternalError."):
			return true
		}
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func isRetryableCloudError(err error) bool {
	return IsRetryableError(err)
}

// IsRetryableCloudError 是 IsRetryableError 的导出别名，供其他包统一判断可重试云错误。
func IsRetryableCloudError(err error) bool {
	return IsRetryableError(err)
}

func normalizeIPv4Source(source string) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "0.0.0.0/0", nil
	}
	if strings.Contains(source, "/") {
		ip, network, err := net.ParseCIDR(source)
		if err != nil || ip.To4() == nil || strings.Contains(source, ":") {
			return "", fmt.Errorf("安全组来源必须是合法的 IPv4 地址或 CIDR：%q", source)
		}
		return network.String(), nil
	}
	ip := net.ParseIP(source)
	if ip == nil || ip.To4() == nil || strings.Contains(source, ":") {
		return "", fmt.Errorf("安全组来源必须是合法的 IPv4 地址或 CIDR：%q", source)
	}
	return ip.To4().String() + "/32", nil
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
