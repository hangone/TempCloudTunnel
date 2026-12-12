package cloud

import (
	"regexp"
	"sort"
	"strings"
)

var PreferredUbuntu = []string{"22.04", "24.04", "20.04"}

type ImageCandidate struct {
	ID           string
	Name         string
	OSName       string
	Architecture string
	State        string
	Source       string
	Type         string
	Deprecated   bool
}

type imageScore struct {
	image ImageCandidate
	rank  int
	extra int
	uefi  int
}

func ChooseImage(images []ImageCandidate) (ImageCandidate, bool) {
	usable := make([]imageScore, 0, len(images))
	versionPattern := regexp.MustCompile(`Ubuntu (?:Server )?(\d{2}\.\d{2})`)
	for _, image := range images {
		if image.ID == "" || image.State != "NORMAL" || image.Source != "OFFICIAL" || image.Deprecated {
			continue
		}
		if image.Type != "" && image.Type != "PUBLIC_IMAGE" {
			continue
		}
		match := versionPattern.FindStringSubmatch(image.OSName)
		if len(match) != 2 {
			continue
		}
		versionRank := len(PreferredUbuntu)
		for index, version := range PreferredUbuntu {
			if match[1] == version {
				versionRank = index
				break
			}
		}
		upperName := strings.ToUpper(image.Name)
		extra := 0
		for _, token := range []string{"GRID", "HCC", "TK4"} {
			if strings.Contains(upperName, token) {
				extra++
			}
		}
		uefi := 0
		if strings.Contains(upperName, "UEFI") {
			uefi = 1
		}
		usable = append(usable, imageScore{image: image, rank: versionRank, extra: extra, uefi: uefi})
	}
	if len(usable) == 0 {
		return ImageCandidate{}, false
	}
	sort.Slice(usable, func(left, right int) bool {
		a := usable[left]
		b := usable[right]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.extra != b.extra {
			return a.extra < b.extra
		}
		if a.uefi != b.uefi {
			return a.uefi < b.uefi
		}
		return a.image.ID < b.image.ID
	})
	return usable[0].image, true
}

func ImageCompatible(image ImageCandidate, instanceType, architecture string) bool {
	if image.ID == "" {
		return false
	}
	imageArchitecture := NormalizeArch(image.Architecture)
	instanceArchitecture := NormalizeArch(architecture)
	if instanceArchitecture != "" && imageArchitecture != "" && imageArchitecture != instanceArchitecture {
		return false
	}
	return instanceType != ""
}

func NormalizeArch(architecture string) string {
	switch strings.ToLower(strings.TrimSpace(architecture)) {
	case "arm", "arm64", "arm_64", "aarch64":
		return "arm"
	case "amd64", "x86", "x86-64", "x86_64":
		return "x86_64"
	default:
		return strings.ToLower(strings.TrimSpace(architecture))
	}
}
