package cloud

import (
	"cmp"
	"regexp"
	"slices"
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

var versionPattern = regexp.MustCompile(`Ubuntu (?:Server )?(\d{2}\.\d{2})`)

func ChooseImage(images []ImageCandidate) (ImageCandidate, bool) {
	var best ImageCandidate
	var bestRank, bestExtra, bestUEFI int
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
		versionRank := slices.Index(PreferredUbuntu, match[1])
		if versionRank < 0 {
			versionRank = len(PreferredUbuntu)
		}
		if best.ID != "" && versionRank > bestRank {
			continue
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
		if best.ID == "" || cmp.Or(versionRank-bestRank, extra-bestExtra, uefi-bestUEFI, strings.Compare(image.ID, best.ID)) < 0 {
			best, bestRank, bestExtra, bestUEFI = image, versionRank, extra, uefi
		}
	}
	return best, best.ID != ""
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
	architecture = strings.ToLower(strings.TrimSpace(architecture))
	switch architecture {
	case "arm", "arm64", "arm_64", "aarch64":
		return "arm"
	case "amd64", "x86", "x86-64", "x86_64":
		return "x86_64"
	default:
		return architecture
	}
}
