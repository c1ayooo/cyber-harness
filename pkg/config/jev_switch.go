package config

import (
	types "github.com/chainreactors/cyber/core/types"
	"google.golang.org/protobuf/proto"
)

// JEVSwitchChange recognizes an edit that only flips the JEV runtime switches
// (mode, learning) — the fields the extension reinstalls at runtime. A field
// the incoming document omits keeps the stored value; credentials and every
// other jev key still use full validation (the rebuild path).
func JEVSwitchChange(current, next *types.DistributeConfig) (mode, learning string, only bool) {
	if current == nil || next == nil {
		return "", "", false
	}
	nextFields := next.GetExtensions()["jev"].GetFields()
	currentFields := current.GetExtensions()["jev"].GetFields()
	mode = nextFields["mode"].GetStringValue()
	if mode == "" {
		mode = currentFields["mode"].GetStringValue()
	}
	learning = nextFields["learning"].GetStringValue()
	if learning == "" {
		learning = currentFields["learning"].GetStringValue()
	}
	if (mode != "off" && mode != "auto") || (learning != "auto" && learning != "frozen") {
		return "", "", false
	}
	left, right := proto.CloneOf(current), proto.CloneOf(next)
	for _, config := range []*types.DistributeConfig{left, right} {
		if values := config.GetExtensions()["jev"]; values != nil {
			delete(values.Fields, "mode")
			delete(values.Fields, "learning")
			if len(values.Fields) == 0 {
				delete(config.Extensions, "jev")
			}
		}
	}
	return mode, learning, proto.Equal(left, right)
}
