package config

import (
	"reflect"
	"testing"
)

func TestEnvOverrides(t *testing.T) {
	t.Setenv("CITTOK_SECURE_COOKIES", "true")
	t.Setenv("CITTOK_SCREEN_COMMAND", "/opt/screen/bin/python  /opt/screen/check.py")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !c.SecureCookies {
		t.Error("CITTOK_SECURE_COOKIES=true not applied")
	}
	want := []string{"/opt/screen/bin/python", "/opt/screen/check.py"}
	if !reflect.DeepEqual(c.ScreenCommand, want) {
		t.Errorf("ScreenCommand = %q, want %q", c.ScreenCommand, want)
	}

	t.Setenv("CITTOK_SECURE_COOKIES", "maybe")
	if _, err := Load(""); err == nil {
		t.Error("expected an error for CITTOK_SECURE_COOKIES=maybe")
	}
}
