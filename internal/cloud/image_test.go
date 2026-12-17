package cloud

import (
	"context"
	"fmt"
	"strings"
	"testing"

	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
)

func TestChooseImageFiltersUnusableImages(t *testing.T) {
	images := []ImageCandidate{
		{ID: "", Name: "missing-id", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-state", Name: "bad-state", OSName: "Ubuntu Server 22.04 LTS", State: "CREATING", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-source", Name: "custom", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "CUSTOM", Type: "PUBLIC_IMAGE"},
		{ID: "img-deprecated", Name: "deprecated", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE", Deprecated: true},
		{ID: "img-private", Name: "private", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PRIVATE_IMAGE"},
		{ID: "img-missing-type", Name: "missing-type", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-debian", Name: "debian", OSName: "Debian 12", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-valid", Name: "valid", OSName: "Ubuntu Server 24.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
	}

	selected, ok := ChooseImage(images)
	if !ok {
		t.Fatal("没有选择可用镜像")
	}
	if selected.ID != "img-valid" {
		t.Fatalf("选择镜像 %q，期望 img-valid", selected.ID)
	}

	if selected, ok := ChooseImage(images[:7]); ok {
		t.Fatalf("不可用镜像仍返回了 %q", selected.ID)
	}
}

func TestChooseImagePrefersUbuntu2204(t *testing.T) {
	images := []ImageCandidate{
		{ID: "img-a-2404", Name: "ubuntu-2404", OSName: "Ubuntu Server 24.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-b-2004", Name: "ubuntu-2004", OSName: "Ubuntu Server 20.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-z-2204", Name: "ubuntu-2204-grid-uefi", OSName: "Ubuntu Server 22.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
	}

	selected, ok := ChooseImage(images)
	if !ok {
		t.Fatal("没有选择可用镜像")
	}
	if selected.ID != "img-z-2204" {
		t.Fatalf("选择镜像 %q，期望 img-z-2204", selected.ID)
	}
}

func TestChooseImagePrefersPlainImageAtSameVersion(t *testing.T) {
	images := []ImageCandidate{
		{ID: "img-a-extra", Name: "ubuntu-2204-grid-uefi", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
		{ID: "img-z-plain", Name: "ubuntu-2204", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PUBLIC_IMAGE"},
	}

	selected, ok := ChooseImage(images)
	if !ok {
		t.Fatal("没有选择可用镜像")
	}
	if selected.ID != "img-z-plain" {
		t.Fatalf("选择镜像 %q，期望 img-z-plain", selected.ID)
	}
}

func TestImageCompatibleHandlesArm64Alias(t *testing.T) {
	armImage := ImageCandidate{ID: "img-arm", Architecture: "arm64"}
	if !ImageCompatible(armImage, "SA3.MEDIUM4", "arm") {
		t.Fatal("arm64 镜像没有与 arm 机型匹配")
	}
	if ImageCompatible(armImage, "SA3.MEDIUM4", "x86_64") {
		t.Fatal("arm64 镜像与 x86_64 机型匹配")
	}

	x86Image := ImageCandidate{ID: "img-x86", Architecture: "x86_64"}
	if ImageCompatible(x86Image, "S5.MEDIUM4", "arm") {
		t.Fatal("x86_64 镜像与 arm 机型匹配")
	}
	if ImageCompatible(ImageCandidate{Architecture: "arm_64"}, "SA3.MEDIUM4", "arm") {
		t.Fatal("缺少镜像 ID 仍匹配")
	}
	if ImageCompatible(armImage, "", "arm") {
		t.Fatal("缺少机型仍匹配")
	}
}

func TestImageCompatibleRejectsUnknownArchitecture(t *testing.T) {
	armImage := ImageCandidate{ID: "img-arm", Architecture: "arm64"}
	if ImageCompatible(armImage, "SA3.MEDIUM4", "") {
		t.Fatal("未知机型架构被判定为兼容")
	}
	unknownImage := ImageCandidate{ID: "img-unknown", Architecture: ""}
	if ImageCompatible(unknownImage, "S5.MEDIUM4", "x86_64") {
		t.Fatal("未知镜像架构被判定为兼容")
	}
}

func TestPickImageRejectsUnknownArchitecture(t *testing.T) {
	client := &TencentClient{}
	_, err := client.pickImage(context.Background(), nil, "S5.MEDIUM4", "")
	if err == nil || !strings.Contains(err.Error(), "--image-id") {
		t.Fatalf("未知架构错误 = %v，期望提示 --image-id", err)
	}
}

func TestPickImageWithFetcherPaginatesWithoutTotalCount(t *testing.T) {
	firstPage := make([]*cvm.Image, 0, imagePageSize)
	for index := range imagePageSize {
		firstPage = append(firstPage, &cvm.Image{
			ImageId:      stringPtr(fmt.Sprintf("img-debian-%03d", index)),
			OsName:       stringPtr("Debian 12"),
			ImageState:   stringPtr("NORMAL"),
			ImageSource:  stringPtr("OFFICIAL"),
			ImageType:    stringPtr("PUBLIC_IMAGE"),
			Architecture: stringPtr("x86_64"),
		})
	}
	secondPage := []*cvm.Image{{
		ImageId:      stringPtr("img-ubuntu-2204"),
		ImageName:    stringPtr("ubuntu-2204"),
		OsName:       stringPtr("Ubuntu Server 22.04 LTS"),
		ImageState:   stringPtr("NORMAL"),
		ImageSource:  stringPtr("OFFICIAL"),
		ImageType:    stringPtr("PUBLIC_IMAGE"),
		Architecture: stringPtr("x86_64"),
	}}
	var offsets []uint64
	var limits []uint64
	calls := 0
	fetch := func(_ context.Context, request *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error) {
		calls++
		offsets = append(offsets, value(request.Offset))
		limits = append(limits, value(request.Limit))
		if calls == 1 {
			return &cvm.DescribeImagesResponse{Response: &cvm.DescribeImagesResponseParams{ImageSet: firstPage}}, nil
		}
		return &cvm.DescribeImagesResponse{Response: &cvm.DescribeImagesResponseParams{ImageSet: secondPage}}, nil
	}
	request := newUbuntuImageRequest("S5.MEDIUM4")
	image, err := pickImageWithFetcher(context.Background(), request, "S5.MEDIUM4", "x86_64", fetch)
	if err != nil {
		t.Fatalf("翻页查询镜像失败：%v", err)
	}
	if image.ID != "img-ubuntu-2204" {
		t.Fatalf("选择镜像 = %q，期望 img-ubuntu-2204", image.ID)
	}
	if calls != 2 || len(offsets) != 2 || offsets[0] != 0 || offsets[1] != imagePageSize {
		t.Fatalf("翻页调用 = %d，offsets = %v", calls, offsets)
	}
	if limits[0] != imagePageSize || limits[1] != imagePageSize {
		t.Fatalf("翻页 Limit = %v，期望 %d", limits, imagePageSize)
	}
	if value(request.InstanceType) != "S5.MEDIUM4" {
		t.Fatalf("请求 InstanceType = %q", value(request.InstanceType))
	}
}

func TestPickImageWithFetcherStopsAtPageLimit(t *testing.T) {
	page := make([]*cvm.Image, 0, imagePageSize)
	page = append(page, &cvm.Image{
		ImageId:      stringPtr("img-ubuntu-2204"),
		OsName:       stringPtr("Ubuntu Server 22.04 LTS"),
		ImageState:   stringPtr("NORMAL"),
		ImageSource:  stringPtr("OFFICIAL"),
		ImageType:    stringPtr("PUBLIC_IMAGE"),
		Architecture: stringPtr("x86_64"),
	})
	for index := 1; index < imagePageSize; index++ {
		page = append(page, &cvm.Image{ImageId: stringPtr(fmt.Sprintf("img-extra-%03d", index))})
	}
	calls := 0
	fetch := func(context.Context, *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error) {
		calls++
		return &cvm.DescribeImagesResponse{Response: &cvm.DescribeImagesResponseParams{ImageSet: page}}, nil
	}
	request := newUbuntuImageRequest("S5.MEDIUM4")
	image, err := pickImageWithFetcher(context.Background(), request, "S5.MEDIUM4", "x86_64", fetch)
	if err != nil || image.ID != "img-ubuntu-2204" {
		t.Fatalf("镜像 = %#v，错误 = %v", image, err)
	}
	if calls != maxImagePages {
		t.Fatalf("无 TotalCount 满页时调用 %d 次，期望上限 %d 次", calls, maxImagePages)
	}
}

func TestPickImageWithFetcherStopsAtKnownTotalCount(t *testing.T) {
	page := make([]*cvm.Image, 0, imagePageSize)
	page = append(page, &cvm.Image{
		ImageId:      stringPtr("img-ubuntu-2204"),
		OsName:       stringPtr("Ubuntu Server 22.04 LTS"),
		ImageState:   stringPtr("NORMAL"),
		ImageSource:  stringPtr("OFFICIAL"),
		ImageType:    stringPtr("PUBLIC_IMAGE"),
		Architecture: stringPtr("x86_64"),
	})
	for index := 1; index < imagePageSize; index++ {
		page = append(page, &cvm.Image{ImageId: stringPtr(fmt.Sprintf("img-extra-%03d", index))})
	}
	total := int64(imagePageSize)
	calls := 0
	fetch := func(context.Context, *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error) {
		calls++
		return &cvm.DescribeImagesResponse{Response: &cvm.DescribeImagesResponseParams{
			ImageSet:   page,
			TotalCount: &total,
		}}, nil
	}
	request := newUbuntuImageRequest("S5.MEDIUM4")
	if _, err := pickImageWithFetcher(context.Background(), request, "S5.MEDIUM4", "x86_64", fetch); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("已知总数时调用 %d 次，期望 1 次", calls)
	}
}

func TestPickImageWithFetcherRejectsNilResponse(t *testing.T) {
	fetch := func(context.Context, *cvm.DescribeImagesRequest) (*cvm.DescribeImagesResponse, error) {
		return nil, nil
	}
	request := newUbuntuImageRequest("S5.MEDIUM4")
	if _, err := pickImageWithFetcher(context.Background(), request, "S5.MEDIUM4", "x86_64", fetch); err == nil {
		t.Fatal("nil 镜像响应返回 nil 错误")
	}
}

func TestNormalizeArch(t *testing.T) {
	tests := map[string]string{
		"arm_64":  "arm",
		"ARM64":   "arm",
		"aarch64": "arm",
		"x86_64":  "x86_64",
		"AMD64":   "x86_64",
		"":        "",
	}
	for input, expected := range tests {
		if actual := NormalizeArch(input); actual != expected {
			t.Fatalf("NormalizeArch(%q) = %q，期望 %q", input, actual, expected)
		}
	}
}
