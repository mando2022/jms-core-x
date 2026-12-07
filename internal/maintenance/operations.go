package maintenance

// These definitions are the public catalogue. Commands remain registered server code.
type Operation struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Family          string `json:"family"`
	Description     string `json:"description"`
	RequiresSession bool   `json:"requires_session"`
	ChangesDevice   bool   `json:"changes_device"`
}

func Operations() []Operation {
	return []Operation{
		{"connect", "Connect SSH", "SSH management", "Test login and command execution. You confirm the selected endpoint.", false, false},
		{"diagnose", "Read device configuration", "OpenWrt", "Read the live board, LAN bridge and network configuration without changes.", false, false},
		{"configure_bridge_mac", "Fix MAC until factory reset", "OpenWrt", "Save the displayed Managed MAC in LAN configuration. Use Reboot device afterward.", true, true},
		{"configure_factory_mac", "Fix MAC permanently", "OpenWrt", "Back up and repair blank factory MAC cells on a matching NAND layout. Load the installed matching mtd-rw module if required and restore protection afterward.", true, true},
		{"replace_bridge_mac", "Change LAN MAC until factory reset", "Manual MAC replacement", "Enter a new LAN bridge MAC for a duplicate-address case. Separate from changing-MAC repair. Reboot separately.", true, true},
		{"replace_factory_mac", "Replace factory LAN / WAN MACs", "Manual MAC replacement", "Explicit replacement of existing LAN/WAN cells on the supported factory layout. Enter a new base MAC; reboot separately.", true, true},
		{"replace_g500_base_mac", "Replace G500 Base MAC + factory reset", "G500 duplicate MAC replacement", "Write the entered Base MAC to Config on mercury,mc-g500. Full backup and read-back precede factory reset and reboot; all settings are erased.", true, true},
		{"reboot", "Reboot device", "SSH management", "Run the Firmware group's registered SSH reboot command. SSH acceptance does not verify that the device restarted.", true, true},
	}
}
func RegisteredOperation(id string) bool {
	switch id {
	case "connect", "diagnose", "verify", "configure_bridge_mac", "configure_factory_mac", "reboot", "replace_bridge_mac", "replace_factory_mac", "replace_g500_base_mac":
		return true
	}
	return false
}

func ManualMACOperation(id string) bool {
	return id == "replace_bridge_mac" || id == "replace_factory_mac" || id == "replace_g500_base_mac"
}
func WritingOperation(id string) bool {
	return id == "reboot" || id == "configure_bridge_mac" || id == "configure_factory_mac" || ManualMACOperation(id)
}
func FactoryMACOperation(id string) bool {
	return id == "configure_factory_mac" || id == "replace_factory_mac"
}
