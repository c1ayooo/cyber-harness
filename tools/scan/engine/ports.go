package engine

import (
	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils"
	zombiepkg "github.com/chainreactors/zombie/pkg"
)

// The port table lives in three process globals: gogo's utils.PrePort, spray's
// pkg.PortPreset and zombie's fingers/resources.PrePort. Each library carries
// its own instance layer; this is the one entry point that writes all three, in
// that order, so a caller cannot move one without the others. Reads come from
// gogo, the copy the other two are written alongside.
//
// The rules are per name: an instance entry replaces a built-in of the same
// name (ports and tags) and a new name is appended. The name is the preset name
// (`top1`, `web`, ...), matched case-insensitively.

// AddPortPreset adds or replaces one port preset in all three engines.
func AddPortPreset(config *utils.PortConfig) {
	if config == nil {
		return
	}
	gogopkg.AddInstancePortPreset(config)
	spraypkg.AddInstancePortPreset(config)
	zombiepkg.AddInstancePortPreset(config)
}

// RemovePortPreset drops one preset from all three engines and restores the
// built-in of the same name, if there is one.
func RemovePortPreset(name string) {
	gogopkg.RemoveInstancePortPreset(name)
	spraypkg.RemoveInstancePortPreset(name)
	zombiepkg.RemoveInstancePortPreset(name)
}

// SetInstancePortPresets replaces the whole port layer in all three engines.
func SetInstancePortPresets(configs []*utils.PortConfig) {
	gogopkg.SetInstancePortPresets(configs)
	spraypkg.SetInstancePortPresets(configs)
	zombiepkg.SetInstancePortPresets(configs)
}

// InstancePortPresets returns a copy of the instance port layer.
func InstancePortPresets() []*utils.PortConfig {
	return gogopkg.InstancePortPresets()
}
