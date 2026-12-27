package kascap

import (
	"reflect"
	"testing"
)

// KAS reads clientCapabilities._meta.kiro.compactionSelect as an object at the top level; under settings it reads
// nothing and never asks.
func TestCapabilitiesDeclareCompactionSelectWhenTrimOn(t *testing.T) {
	caps := Capabilities(&EngineSpawn{CompactionTrim: true})
	if got, want := caps["compactionSelect"], map[string]any{}; !reflect.DeepEqual(got, want) {
		t.Errorf("Capabilities(CompactionTrim)[compactionSelect] = %#v, want %#v at the top level", got, want)
	}
	if settings, _ := caps[settingsKey].(map[string]any); settings != nil {
		if got, present := settings["compactionSelect"]; present {
			t.Errorf("compactionSelect sits under settings as %#v, where KAS never reads it", got)
		}
	}
}

func TestCapabilitiesOmitCompactionSelectWhenTrimOff(t *testing.T) {
	if got, present := Capabilities(&EngineSpawn{})["compactionSelect"]; present {
		t.Errorf("Capabilities() with the trim off declares compactionSelect %#v; off must declare nothing", got)
	}
	for _, tc := range sessionMatrix {
		if got, present := SessionMeta(&tc.spawn)["compactionSelect"]; present {
			t.Errorf("%s: SessionMeta carries compactionSelect %#v; KAS reads it only at initialize", tc.name, got)
		}
	}
}
