package xt //nolint:testpackage // tests call unexported extract helpers.

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const windows = "windows"

type modeMember struct {
	name string
	kind byte
	mode int64
	body []byte
}

func modeTar(t *testing.T, members ...modeMember) []byte {
	t.Helper()

	var buf bytes.Buffer

	writer := tar.NewWriter(&buf)

	for _, member := range members {
		err := writer.WriteHeader(&tar.Header{
			Name: member.name, Typeflag: member.kind, Mode: member.mode, Size: int64(len(member.body)),
		})
		if err != nil {
			t.Fatal(err)
		}

		_, err = writer.Write(member.body)
		if err != nil {
			t.Fatal(err)
		}
	}

	err := writer.Close()
	if err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// The modes here have no group or other bits, so any usual umask gives the same result.
func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != want {
		t.Errorf("%s: mode = %v, want %v", path, info.Mode().Perm(), want)
	}
}

func TestExtractModes(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == windows {
		t.Skip("unix file modes")
	}

	dir := t.TempDir()
	archive := filepath.Join(dir, "outer.tar")
	inner := modeTar(t,
		modeMember{"private/", tar.TypeDir, 0o700, nil},
		modeMember{"private/inner.key", tar.TypeReg, 0o600, []byte("key")},
		modeMember{"private/inner.sh", tar.TypeReg, 0o700, []byte("run")},
	)

	err := os.WriteFile(archive, modeTar(t,
		modeMember{"secret/", tar.TypeDir, 0o700, nil},
		modeMember{"secret/outer.key", tar.TypeReg, 0o600, []byte("key")},
		modeMember{"secret/outer.sh", tar.TypeReg, 0o700, []byte("run")},
		modeMember{"secret/inner.tar", tar.TypeReg, 0o600, inner},
	), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		file, dir              FileMode
		wantKey, wantRun, wDir os.FileMode
	}{
		"archive":    {0, 0, 0o600, 0o700, 0o700},
		"configured": {0o400, 0o700, 0o400, 0o400, 0o700},
		"file only":  {0o600, 0, 0o600, 0o600, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "out")
			job := &Job{
				Paths: []string{archive}, Output: out, Recurse: true, FileMode: test.file, DirMode: test.dir,
			}
			_ = job.String() // main logs the job first, and that must not set the modes.
			Extract(job)

			secret := filepath.Join(out, "secret")
			checkMode(t, filepath.Join(secret, "outer.key"), test.wantKey)
			checkMode(t, filepath.Join(secret, "outer.sh"), test.wantRun)
			checkMode(t, filepath.Join(secret, "private", "inner.key"), test.wantKey)
			checkMode(t, filepath.Join(secret, "private", "inner.sh"), test.wantRun)

			if test.wDir != 0 {
				checkMode(t, secret, test.wDir)
				checkMode(t, filepath.Join(secret, "private"), test.wDir)
			}
		})
	}
}
