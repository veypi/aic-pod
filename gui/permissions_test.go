package gui

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/plugins/permissionflow"
)

func TestPermStatusKey(t *testing.T) {
	if got := permStatusKey(nil, permissionflow.Granted); got != "settings.perm_granted" {
		t.Fatalf("granted key = %q", got)
	}
	for _, st := range []permissionflow.Status{permissionflow.Denied, permissionflow.NotDetermined, permissionflow.Unknown} {
		if got := permStatusKey(nil, st); got != "settings.perm_denied" {
			t.Fatalf("status %v key = %q", st, got)
		}
	}
	if got := permStatusKey(errors.New("tcc failed"), permissionflow.Granted); got != "settings.perm_unknown" {
		t.Fatalf("error key = %q", got)
	}
}

func TestPermActionKey(t *testing.T) {
	if got := permActionKey(permissionflow.Microphone, permissionflow.NotDetermined); got != "settings.perm_request" {
		t.Fatalf("undetermined mic = %q", got)
	}
	if got := permActionKey(permissionflow.Microphone, permissionflow.Denied); got != "settings.perm_open_settings" {
		t.Fatalf("denied mic = %q", got)
	}
	if got := permActionKey(permissionflow.Microphone, permissionflow.Granted); got != "settings.perm_open_settings" {
		t.Fatalf("granted mic = %q", got)
	}
	for _, p := range []permissionflow.Permission{permissionflow.Accessibility, permissionflow.ScreenRecording} {
		for _, st := range []permissionflow.Status{permissionflow.Denied, permissionflow.Granted} {
			if got := permActionKey(p, st); got != "settings.perm_authorize" {
				t.Fatalf("%v/%v action = %q", p, st, got)
			}
		}
	}
}
