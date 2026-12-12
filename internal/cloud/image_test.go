package cloud

import "testing"

func TestChooseImageFiltersUnusableImages(t *testing.T) {
	images := []ImageCandidate{
		{ID: "", Name: "missing-id", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-state", Name: "bad-state", OSName: "Ubuntu Server 22.04 LTS", State: "CREATING", Source: "OFFICIAL"},
		{ID: "img-source", Name: "custom", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "CUSTOM"},
		{ID: "img-deprecated", Name: "deprecated", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Deprecated: true},
		{ID: "img-private", Name: "private", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL", Type: "PRIVATE_IMAGE"},
		{ID: "img-debian", Name: "debian", OSName: "Debian 12", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-valid", Name: "valid", OSName: "Ubuntu Server 24.04 LTS", State: "NORMAL", Source: "OFFICIAL"},
	}

	selected, ok := ChooseImage(images)
	if !ok {
		t.Fatal("没有选择可用镜像")
	}
	if selected.ID != "img-valid" {
		t.Fatalf("选择镜像 %q，期望 img-valid", selected.ID)
	}

	if selected, ok := ChooseImage(images[:6]); ok {
		t.Fatalf("不可用镜像仍返回了 %q", selected.ID)
	}
}

func TestChooseImagePrefersUbuntu2204(t *testing.T) {
	images := []ImageCandidate{
		{ID: "img-a-2404", Name: "ubuntu-2404", OSName: "Ubuntu Server 24.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-b-2004", Name: "ubuntu-2004", OSName: "Ubuntu Server 20.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-z-2204", Name: "ubuntu-2204-grid-uefi", OSName: "Ubuntu Server 22.04 LTS", Architecture: "x86_64", State: "NORMAL", Source: "OFFICIAL"},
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
		{ID: "img-a-extra", Name: "ubuntu-2204-grid-uefi", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL"},
		{ID: "img-z-plain", Name: "ubuntu-2204", OSName: "Ubuntu Server 22.04 LTS", State: "NORMAL", Source: "OFFICIAL"},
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
