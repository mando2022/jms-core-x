package deviceactions

import "strings"

type Profile string

const (
	ProfileOpenWrtUBUS  Profile = "openwrt-ubus"
	ProfileDDWRTWeb     Profile = "ddwrt-web"
	ProfileAirOSWeb     Profile = "airos-web"
	ProfileMikroTikREST Profile = "mikrotik-rest"
	ProfileRealtekBoa   Profile = "realtek-boa"
)

func ValidProfile(v string) bool {
	switch Profile(strings.ToLower(strings.TrimSpace(v))) {
	case ProfileOpenWrtUBUS, ProfileDDWRTWeb, ProfileAirOSWeb, ProfileMikroTikREST, ProfileRealtekBoa:
		return true
	default:
		return false
	}
}

func FamilyForProfile(p Profile) Family {
	switch p {
	case ProfileOpenWrtUBUS:
		return FamilyOpenWrt
	case ProfileDDWRTWeb:
		return FamilyDDWRT
	case ProfileAirOSWeb:
		return FamilyUBNT
	case ProfileMikroTikREST:
		return FamilyMikroTik
	case ProfileRealtekBoa:
		return FamilyRealtek
	default:
		return ""
	}
}
