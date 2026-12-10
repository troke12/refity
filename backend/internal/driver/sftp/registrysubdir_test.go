package sftp

import "testing"

func TestRegistrySubdirRefusesEscapes(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../x", "grp/../..", "grp/../../etc", "a\x00b"} {
		if dir, err := registrySubdir(name); err == nil {
			t.Errorf("registrySubdir(%q) = %q, want an error", name, dir)
		}
	}
	for name, want := range map[string]string{"grp": "registry/grp", "grp/app": "registry/grp/app"} {
		if dir, err := registrySubdir(name); err != nil || dir != want {
			t.Errorf("registrySubdir(%q) = %q, %v; want %q", name, dir, err, want)
		}
	}
}
