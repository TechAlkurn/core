package config

import "testing"

func TestIsMasterPasswordKeys(t *testing.T) {
	origGet, origEnv := GetString, legacyMasterPassword
	defer func() { GetString = origGet; legacyMasterPassword = origEnv }()

	cases := []struct {
		name     string
		settings map[string]string
		env      string
		cand     string
		want     bool
	}{
		{"old key", map[string]string{"master_password": "m1"}, "", "m1", true},
		{"new key wins", map[string]string{"login_master_password": "n", "master_password": "m1"}, "", "m1", false},
		{"env fallback", nil, "e", "e", true},
		{"nothing set", nil, "", "x", false},
		{"empty candidate", map[string]string{"master_password": "m1"}, "", "", false},
	}
	for _, tc := range cases {
		GetString = func(k string) string { return tc.settings[k] }
		legacyMasterPassword = tc.env
		if got := isMasterPassword(tc.cand); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
