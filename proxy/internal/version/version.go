package version

import "fmt"

var Revision = "dev"

const (
	Major = 1
	Minor = 1
	Patch = 2
)

func String() string {
	return fmt.Sprintf("hotspot-proxy v%d.%d.%d", Major, Minor, Patch)
}
