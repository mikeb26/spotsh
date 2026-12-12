/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spotsh

type OperatingSystem uint64

const (
	OsNone OperatingSystem = iota
	Ubuntu22_04
	AmazonLinux2
	AmazonLinux2023
	AmazonLinux2023Min
	Debian12
	Ubuntu24_04
	Ubuntu26_04
	Debian13
	CentOS9
	CentOS10

	OsInvalid // must be last
)

const DefaultOperatingSystem = AmazonLinux2023

var osTab = []string{
	OsNone:             "",
	Ubuntu22_04:        "ubuntu22.04",
	AmazonLinux2:       "amzn2",
	AmazonLinux2023:    "amzn2023",
	AmazonLinux2023Min: "amzn2023min",
	Debian12:           "debian12",
	Ubuntu24_04:        "ubuntu24.04",
	Ubuntu26_04:        "ubuntu26.04",
	Debian13:           "debian13",
	CentOS9:            "centos9",
	CentOS10:           "centos10",

	OsInvalid: "invalid",
}

var osMap = make(map[string]OperatingSystem)

var osDescriptions = [...]string{
	Ubuntu22_04:        "Ubuntu 22.04 LTS",
	AmazonLinux2:       "Amazon Linux 2",
	AmazonLinux2023:    "Amazon Linux 2023 (standard)",
	AmazonLinux2023Min: "Amazon Linux 2023 (minimal)",
	Debian12:           "Debian GNU/Linux 12",
	Ubuntu24_04:        "Ubuntu 24.04 LTS",
	Ubuntu26_04:        "Ubuntu 26.04 LTS",
	Debian13:           "Debian GNU/Linux 13",
	CentOS9:            "CentOS Stream 9",
	CentOS10:           "CentOS Stream 10",
}

// Description returns the OS name for display, using the default for an unset
// or invalid OS.
func (os OperatingSystem) Description() string {
	if os == OsNone || os >= OsInvalid {
		os = DefaultOperatingSystem
	}
	return osDescriptions[os]
}

func (os OperatingSystem) String() string {
	idx := int(os)
	if idx < 0 || idx >= len(osTab) {
		idx = int(OsInvalid)
	}

	return osTab[idx]
}

func OsFromString(osStr string) OperatingSystem {
	os, ok := osMap[osStr]
	if !ok {
		return OsInvalid
	}

	return os
}

func (os OperatingSystem) Values() []OperatingSystem {
	return []OperatingSystem{
		Ubuntu22_04,
		AmazonLinux2,
		AmazonLinux2023,
		AmazonLinux2023Min,
		Debian12,
		Ubuntu24_04,
		Ubuntu26_04,
		Debian13,
		CentOS9,
		CentOS10,
	}
}

func init() {
	for idx, osStr := range osTab {
		osMap[osStr] = OperatingSystem(idx)
	}
}
