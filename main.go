//go:build windows

package main

import (
	"fmt"
	"github.com/eiannone/keyboard"
	"github.com/olekukonko/tablewriter"
	"golang.org/x/sys/windows/registry"
	"log"
	"os"
	"strconv"
	"strings"
)

var (
	rootHidPath          = `SYSTEM\CurrentControlSet\Enum\HID`
	KeyNameFlipFlopWheel = "FlipFlopWheel"
)

func listSubKeysNames(key registry.Key) []string {
	stat, err := key.Stat()
	panicOnError(err, "Getting stat of key")

	names, err := key.ReadSubKeyNames(int(stat.SubKeyCount))
	panicOnError(err, "ReadSubKeyNames")

	return names
}

func (d Device) listInstances() []DeviceInstance {
	hidPath := joinPath(rootHidPath, d.id)
	hidKey, err := registry.OpenKey(registry.LOCAL_MACHINE, hidPath, registry.READ)
	panicOnError(err, fmt.Sprintf("HID %s subkey", hidPath))
	defer hidKey.Close()

	hidSubKeys := listSubKeysNames(hidKey)

	var result []DeviceInstance

	for _, hidSubKey := range hidSubKeys {
		subDevice := DeviceInstance{
			parent: d,
			id:     hidSubKey,
		}
		subDevicePath := joinPath(hidPath, hidSubKey)
		subDeviceKey, err := registry.OpenKey(registry.LOCAL_MACHINE, subDevicePath, registry.READ)
		if err != nil {
			WarningLogger.Printf("Failed to open registry key %s: %v", subDevicePath, err)
			continue
		}
		defer subDeviceKey.Close()

		desc, _, err := subDeviceKey.GetStringValue("DeviceDesc")
		if err != nil {
			WarningLogger.Printf("Failed to read DeviceDesc for %s: %v", subDevicePath, err)
			subDeviceKey.Close() // Close early before continue
			continue
		}

		parsedDesc, err := parseDeviceDesc(desc)
		if err != nil {
			WarningLogger.Printf("Failed to parse device description for %s: %v", subDevicePath, err)
			subDeviceKey.Close() // Close early before continue
			continue
		}
		subDevice.desc = parsedDesc

		result = append(result, subDevice)
	}

	return result
}

func parseDeviceDesc(desc string) (deviceDesc, error) {
	commaIndex := strings.Index(desc, ",")
	colonIndex := strings.Index(desc, ";")

	// Validate indices to prevent panic
	if commaIndex == -1 || colonIndex == -1 || commaIndex >= colonIndex {
		return deviceDesc{}, fmt.Errorf("invalid device description format: %q", desc)
	}

	driver := desc[:commaIndex]
	name := desc[colonIndex+1:]

	return deviceDesc{
		driver:     driver,
		deviceType: desc[commaIndex+1 : colonIndex],
		name:       name,
	}, nil
}

func (d deviceDesc) isMouse() bool {
	return d.driver == "@msmouse.inf"
}

func listRootDevices() []Device {
	DebugLogger.Printf("Open %s", rootHidPath)
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, rootHidPath, registry.READ)
	panicOnError(err, "Open HID key")
	defer key.Close()

	rootNames := listSubKeysNames(key)

	DebugLogger.Printf("Got device names\n\t%v", strings.Join(rootNames, "\n\t"))

	var result []Device

	for _, hidName := range rootNames {
		result = append(result, Device{
			id: hidName,
		})
	}

	return result
}

func (d *DeviceInstance) isFlippable() bool {
	log.Println("Checking subdevice ", d)

	deviceParamsPath := d.getDeviceParamsPath()
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, deviceParamsPath, registry.READ)
	panicOnError(err, "Open Device parameters")
	defer key.Close()

	stat, err := key.Stat()
	panicOnError(err, "Device parameters stat")

	valueCount := stat.ValueCount

	if valueCount == 0 {
		return false
	}

	names, err := key.ReadValueNames(int(valueCount))
	panicOnError(err, "Read value names")

	haveFlipValue := contains(names, "FlipFlopWheel")

	return haveFlipValue
}

func (d *DeviceInstance) getDeviceParamsPath() string {
	return joinPath(rootHidPath, d.parent.id, d.id, "Device Parameters")
}

func (d DeviceInstance) getWheelDirection() int {
	if !d.desc.isMouse() {
		DebugLogger.Printf("Skip %s - it's not a mouse", strconv.Quote(d.getFriendlyName()))
		return WHEEL_UNKNOWN
	}

	parametersPath := joinPath(rootHidPath, d.parent.id, d.id, "Device Parameters")
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, parametersPath, registry.READ)
	if err != nil {
		WarningLogger.Printf("Failed to open Device Parameters for %s: %v", d.getFriendlyName(), err)
		return WHEEL_UNKNOWN
	}
	defer key.Close()

	stat, err := key.Stat()
	if err != nil {
		WarningLogger.Printf("Failed to get Device Parameters stat for %s: %v", d.getFriendlyName(), err)
		return WHEEL_UNKNOWN
	}
	valueCount := stat.ValueCount

	if valueCount == 0 {
		return WHEEL_UNKNOWN
	}

	valueNames, err := key.ReadValueNames(int(valueCount))
	if err != nil {
		WarningLogger.Printf("Failed to read value names for %s: %v", d.getFriendlyName(), err)
		return WHEEL_UNKNOWN
	}

	if !contains(valueNames, KeyNameFlipFlopWheel) {
		return WHEEL_UNKNOWN
	}

	wheelFlipFlag, _, err := key.GetIntegerValue(KeyNameFlipFlopWheel)
	if err != nil {
		WarningLogger.Printf("Failed to read FlipFlopWheel value for %s: %v", d.getFriendlyName(), err)
		return WHEEL_UNKNOWN
	}

	DebugLogger.Printf("wheelFlipFlag for %s: %d", d.getFriendlyName(), wheelFlipFlag)

	return int(wheelFlipFlag)
}

func main() {
	InfoLogger.Println("Starting up")

	err := keyboard.Open()
	if err != nil {
		ErrorLogger.Panicf("Failed to initialize keyboard: %v", err)
	}
	defer keyboard.Close()

	selectedIndex := 0

	for {
		rootDevices := listRootDevices()
		configurable := loadDeviceInstances(rootDevices)

		if len(configurable) == 0 {
			fmt.Println("No configurable mouse devices found.")
			fmt.Println("This could mean:")
			fmt.Println("  - No mice are connected")
			fmt.Println("  - The program doesn't have administrator privileges")
			fmt.Println("  - Your mice don't support the FlipFlopWheel registry setting")
			ErrorLogger.Panic("No configurable devices found")
		}

		// Ensure selectedIndex is within bounds
		if selectedIndex >= len(configurable) {
			selectedIndex = len(configurable) - 1
		}
		if selectedIndex < 0 {
			selectedIndex = 0
		}

		clearScreen()
		printInteractiveDevicesTable(configurable, selectedIndex)
		fmt.Println("\nControls:")
		fmt.Println("  ↑/↓ - Navigate")
		fmt.Println("  Enter - Flip selected device")
		fmt.Println("  Q - Quit")

		char, key, err := keyboard.GetKey()
		if err != nil {
			ErrorLogger.Panicf("Failed to read keyboard input: %v", err)
		}

		switch key {
		case keyboard.KeyArrowUp:
			if selectedIndex > 0 {
				selectedIndex--
			}
		case keyboard.KeyArrowDown:
			if selectedIndex < len(configurable)-1 {
				selectedIndex++
			}
		case keyboard.KeyEnter:
			instance := configurable[selectedIndex]
			clearScreen()
			toggleWheel(instance)
			fmt.Println("\nPress any key to continue...")
			keyboard.GetKey()
		}

		if char == 'q' || char == 'Q' {
			clearScreen()
			fmt.Println("Exiting...")
			break
		}
	}
}

func clearScreen() {
	fmt.Print("\033[H\033[2J")
}

func toggleWheel(instance DeviceInstance) {
	currentDirection := instance.getWheelDirection()

	if currentDirection != WHEEL_FLIPPED && currentDirection != WHEEL_NORMAL {
		ErrorLogger.Panicf("Cannot toggle wheel for %s: current direction is unknown or unsupported (value: %d)",
			instance.getFriendlyName(), currentDirection)
	}

	path := joinPath(rootHidPath, instance.GetDevicePath(), "Device Parameters")
	DebugLogger.Printf("Opening registry key for writing: %s", path)
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.WRITE)
	if err != nil {
		ErrorLogger.Panicf("Failed to open registry key for writing: %v", err)
	}
	defer key.Close()

	flippedValue := currentDirection ^ 1
	DebugLogger.Printf("Changing wheel direction from %d to %d for %s",
		currentDirection, flippedValue, instance.getFriendlyName())

	err = key.SetDWordValue("FlipFlopWheel", uint32(flippedValue))
	if err != nil {
		ErrorLogger.Panicf("Failed to set FlipFlopWheel value: %v", err)
	}

	fmt.Printf("\nSuccessfully changed wheel direction for %s from %s to %s\n",
		instance.getFriendlyName(),
		WheelDirectionToString(currentDirection),
		WheelDirectionToString(flippedValue))
	fmt.Println("Please reconnect your mouse or restart your computer for changes to take effect.")
}

func loadDeviceInstances(devices []Device) []DeviceInstance {
	var mice []DeviceInstance

	for _, device := range devices {
		InfoLogger.Println("Processing device", device.id)
		instances := device.listInstances()
		for _, instance := range instances {
			InfoLogger.Println("Processing instance", instance)

			isMouse := instance.desc.isMouse()

			DebugLogger.Println("\tIs mouse:", instance.desc.isMouse())

			if isMouse {
				mice = append(mice, instance)
			}
		}
	}

	return mice
}

func printDevicesTable(configurable []DeviceInstance) {
	fmt.Println("Configurable devices:")

	table := tablewriter.NewWriter(os.Stdout)
	table.SetHeaderAlignment(tablewriter.ALIGN_LEFT)

	for i, device := range configurable {
		wheelDirectionString := WheelDirectionToString(device.getWheelDirection())

		table.Append([]string{
			strconv.Itoa(i),
			device.getFriendlyName(),
			device.parent.id,
			device.id,
			wheelDirectionString,
		})
	}

	table.SetHeader([]string{"Index", "Friendly name", "Device ID", "Device Instance Id", "Wheel direction"})
	table.SetBorder(false)
	table.Render()
}

func printInteractiveDevicesTable(configurable []DeviceInstance, selectedIndex int) {
	fmt.Println("Configurable devices:")
	fmt.Println()

	// Print header
	fmt.Printf("%-6s %-30s %-30s %-25s %-12s\n",
		"Index", "Friendly name", "Device ID", "Instance ID", "Wheel")
	fmt.Println(strings.Repeat("-", 105))

	// Print devices with selection indicator
	for i, device := range configurable {
		wheelDirectionString := WheelDirectionToString(device.getWheelDirection())

		// Add selection indicator
		indicator := "  "
		if i == selectedIndex {
			indicator = "> "
		}

		// Highlight selected row
		if i == selectedIndex {
			fmt.Printf("\033[7m%s%-4d %-30s %-30s %-25s %-12s\033[0m\n",
				indicator,
				i,
				truncateString(device.getFriendlyName(), 30),
				truncateString(device.parent.id, 30),
				truncateString(device.id, 25),
				wheelDirectionString)
		} else {
			fmt.Printf("%s%-4d %-30s %-30s %-25s %-12s\n",
				indicator,
				i,
				truncateString(device.getFriendlyName(), 30),
				truncateString(device.parent.id, 30),
				truncateString(device.id, 25),
				wheelDirectionString)
		}
	}
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func (d DeviceInstance) GetDevicePath() string {
	return fmt.Sprintf(`%s\%s`, d.parent.id, d.id)
}

func (d DeviceInstance) getFriendlyName() string {
	return d.desc.name
}

func WheelDirectionToString(dir int) string {
	switch dir {
	case WHEEL_UNKNOWN:
		return "Unknown"
	case WHEEL_NORMAL:
		return "Normal"
	case WHEEL_FLIPPED:
		return "Flipped"
	default:
		panic(fmt.Sprintf("Argument out of range %v", dir))
	}
}
