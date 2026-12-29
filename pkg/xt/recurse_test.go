package xt //nolint:testpackage // tests call unexported extract helpers.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRecurseZipInZip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	inner := zipBytes(t, "hello.txt", []byte("nested"))
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, "inner.zip", inner)

	out := filepath.Join(dir, "out")
	Extract(&Job{Paths: []string{outer}, Output: out})

	_, err := os.Stat(filepath.Join(out, "hello.txt"))
	if !os.IsNotExist(err) {
		t.Fatal("recurse is on by default")
	}

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, FileMode: 0o600})

	got, err := os.ReadFile(filepath.Join(out, "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "nested" {
		t.Fatalf("nested file = %q, %v", got, err)
	}

	info, err := os.Stat(filepath.Join(out, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}

	// Windows has no permission bits; Go reports 0666 for a writable file.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("nested mode = %v", info.Mode())
	}
}

func TestRecurseThirdLevelStaysPacked(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	hello := zipBytes(t, "hello.txt", []byte("deep"))
	mid := zipBytes(t, "inner.zip", hello)
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, "mid.zip", mid)

	out := filepath.Join(dir, "out")
	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true})

	_, err := os.Stat(filepath.Join(out, "inner.zip"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = os.Stat(filepath.Join(out, "hello.txt"))
	if !os.IsNotExist(err) {
		t.Fatal("third level was extracted")
	}
}

func TestRecurseContinuesAfterNestedFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	good := zipBytes(t, "hello.txt", []byte("ok"))
	outer := filepath.Join(dir, "outer.zip")
	writeZipFiles(t, outer, []namedFile{{"bad.zip", []byte("not a zip")}, {"good.zip", good}})

	out := filepath.Join(dir, "out")
	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true})

	got, err := os.ReadFile(filepath.Join(out, "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "ok" {
		t.Fatalf("job stopped after nested failure: %q %v", got, err)
	}

	_, err = os.Stat(filepath.Join(out, "bad.zip"))
	if err != nil {
		t.Fatal("nested archive was deleted")
	}
}

func TestRecurseArchiveInTar(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	archive := filepath.Join(dir, "bundle.tar")
	writeTar(t, archive, "nested/inner.zip", zipBytes(t, "hello.txt", []byte("from tar")))

	out := filepath.Join(dir, "out")
	Extract(&Job{Paths: []string{archive}, Output: out, Recurse: true})

	got, err := os.ReadFile(filepath.Join(out, "nested", "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "from tar" {
		t.Fatalf("tar member = %q, %v", got, err)
	}
}

func TestRecurseLeavesUnrelatedArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")

	err := os.MkdirAll(out, 0o750)
	if err != nil {
		t.Fatal(err)
	}

	writeZip(t, filepath.Join(out, "other.zip"), "secret.txt", []byte("nope"))
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, "hello.txt", []byte("yes"))

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true})

	_, statErr := os.Stat(filepath.Join(out, "secret.txt"))
	if !os.IsNotExist(statErr) {
		t.Fatal("unrelated archive in the output folder was extracted")
	}
}

func TestRecurseSquashRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	inner := zipBytes(t, "only/hello.txt", []byte("up"))
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, "root/inner.zip", inner)

	out := filepath.Join(dir, "out")
	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, SquashRoot: true})

	got, err := os.ReadFile(filepath.Join(out, "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "up" {
		t.Fatalf("squashed nested file = %q, %v", got, err)
	}
}

func TestRecurseSquashRootRelativeOutput(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	inner := zipBytes(t, "only/hello.txt", []byte("rel"))
	writeZip(t, filepath.Join(dir, "outer.zip"), "root/inner.zip", inner)

	Extract(&Job{Paths: []string{"outer.zip"}, Output: "out", Recurse: true, SquashRoot: true})

	got, err := os.ReadFile(filepath.Join(dir, "out", "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "rel" {
		t.Fatalf("relative squash = %q, %v", got, err)
	}
}

func TestRecurseSquashSkipsPreexisting(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")

	err := os.MkdirAll(out, 0o750)
	if err != nil {
		t.Fatal(err)
	}

	writeZip(t, filepath.Join(out, "keep.zip"), "secret.txt", []byte("nope"))
	archive := filepath.Join(dir, "dot.tar")
	writeTar(t, archive, "./inside.zip", zipBytes(t, "hello.txt", []byte("yes")))

	Extract(&Job{Paths: []string{archive}, Output: out, Recurse: true, SquashRoot: true})

	got, err := os.ReadFile(filepath.Join(out, "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "yes" {
		t.Fatalf("nested from dot tar = %q, %v", got, err)
	}

	_, statErr := os.Stat(filepath.Join(out, "secret.txt"))
	if !os.IsNotExist(statErr) {
		t.Fatal("pre-existing archive was extracted")
	}
}

// A tar lists its folder entries. One that was already on disk can hold
// archives this job did not write.
func TestRecurseLeavesArchiveInExistingFolder(t *testing.T) {
	t.Parallel()

	for _, squash := range []bool{false, true} {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		archive := filepath.Join(dir, "bundle.tar")

		mkdir(t, filepath.Join(out, "data"))
		writeZip(t, filepath.Join(out, "data", "old.zip"), "secret.txt", []byte("nope"))
		// Two roots, so squash has nothing to move.
		writeTarFiles(t, archive, []namedFile{
			{"data/", nil},
			{"data/new.zip", zipBytes(t, "hello.txt", []byte("yes"))},
			{"note.txt", []byte("root two")},
		})

		Extract(&Job{Paths: []string{archive}, Output: out, Recurse: true, SquashRoot: squash})

		got, err := os.ReadFile(filepath.Join(out, "data", "hello.txt")) //nolint:gosec
		if err != nil || string(got) != "yes" {
			t.Errorf("squash %v: new archive = %q, %v", squash, got, err)
		}

		_, err = os.Stat(filepath.Join(out, "data", "secret.txt"))
		if !os.IsNotExist(err) {
			t.Errorf("squash %v: archive already in the folder was extracted", squash)
		}
	}
}

// Squash returns the folders it moved, not the files in them.
func TestRecurseSquashSearchesMovedFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, "root/sub/inner.zip", zipBytes(t, "hello.txt", []byte("moved")))

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, SquashRoot: true})

	got, err := os.ReadFile(filepath.Join(out, "sub", "hello.txt")) //nolint:gosec
	if err != nil || string(got) != "moved" {
		t.Fatalf("archive in a moved folder = %q, %v", got, err)
	}
}

// Squash moves everything in the root folder, including what was there before.
func TestRecurseSquashIntoExistingRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	outer := filepath.Join(dir, "outer.zip")

	mkdir(t, filepath.Join(out, "root"))
	writeZip(t, filepath.Join(out, "root", "old.zip"), "secret.txt", []byte("nope"))
	writeZip(t, outer, "root/inner.zip", zipBytes(t, "hello.txt", []byte("yes")))

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, SquashRoot: true})

	_, err := os.Stat(filepath.Join(out, "secret.txt"))
	if !os.IsNotExist(err) {
		t.Fatal("archive that was already in the root folder was extracted")
	}
}

// The root folder holds a folder with its own name, which takes its place.
func TestRecurseSquashReplacesExistingRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	outer := filepath.Join(dir, "outer.zip")

	mkdir(t, filepath.Join(out, "root"))
	writeZip(t, filepath.Join(out, "root", "old.zip"), "secret.txt", []byte("nope"))
	writeZip(t, outer, "root/root/inner.zip", zipBytes(t, "hello.txt", []byte("yes")))

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, SquashRoot: true})

	wantFile(t, filepath.Join(out, "old.zip"), true) // squash moved it.
	wantFile(t, filepath.Join(out, "secret.txt"), false)
}

func TestRecurseSkipsReplacedArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	outer := filepath.Join(dir, "outer.zip")
	third := zipBytes(t, "third.txt", []byte("third level"))

	writeZipFiles(t, outer, []namedFile{
		{"a.zip", zipBytes(t, "b.zip", third)},
		{"b.zip", zipBytes(t, "second.txt", []byte("2"))},
		{"c.zip", zipBytes(t, "hello.txt", []byte("yes"))},
	})

	Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true})

	wantFile(t, filepath.Join(out, "third.txt"), false)
	wantFile(t, filepath.Join(out, "hello.txt"), true)
}

func TestRecurseSkipsDotFolders(t *testing.T) {
	t.Parallel()

	for _, squash := range []bool{false, true} {
		// The output folder's own path does not count.
		dir := filepath.Join(t.TempDir(), ".cache")
		out := filepath.Join(dir, "out")
		outer := filepath.Join(dir, "outer.zip")

		mkdir(t, dir)
		writeZipFiles(t, outer, []namedFile{
			{"root/.hidden/sub/inner.zip", zipBytes(t, "secret.txt", []byte("nope"))},
			{"root/sub/inner.zip", zipBytes(t, "hello.txt", []byte("yes"))},
		})

		Extract(&Job{Paths: []string{outer}, Output: out, Recurse: true, SquashRoot: squash})

		root := out
		if !squash {
			root = filepath.Join(out, "root")
		}

		wantFile(t, filepath.Join(root, ".hidden", "sub", "secret.txt"), false)
		wantFile(t, filepath.Join(root, "sub", "hello.txt"), true)
	}
}

// A tar can name its members with the output folder's own path.
func TestRecurseAbsoluteTarName(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a drive letter is not a valid folder name")
	}

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	old := filepath.Join(out, "same.zip")
	archive := filepath.Join(dir, "bundle.tar")

	mkdir(t, out)
	writeZip(t, old, "secret.txt", []byte("nope"))
	writeTar(t, archive, old, zipBytes(t, "hello.txt", []byte("yes")))

	Extract(&Job{Paths: []string{archive}, Output: out, Recurse: true})

	wantFile(t, filepath.Join(out, "secret.txt"), false)
	wantFile(t, filepath.Join(out, out, "hello.txt"), true)
}

func TestNestedArchiveDiscImage(t *testing.T) {
	t.Parallel()

	const (
		isoSignature = 0x8001
		sector       = 2048
	)

	dir := t.TempDir()
	disc := make([]byte, isoSignature+sector)
	copy(disc[isoSignature:], "CD001")

	writeFile(t, filepath.Join(dir, "disc.img"), string(disc))
	writeFile(t, filepath.Join(dir, "raw.img"), "a raw disk")

	got := baseNames((&Job{}).nestedArchives(dir, []string{"disc.img", "raw.img"}, nil, nil))
	if !sameNames(got, []string{"disc.img"}) {
		t.Fatalf("names = %v", got)
	}
}

func TestNestedArchiveNameRules(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	zipName := "a.zip"
	names := []string{"vol.part1.rar", "vol.part2.rar", "movie.r00", "movie.rar", "lone.r00", "note.txt", zipName}

	for _, name := range names {
		writeFile(t, filepath.Join(dir, name), "x")
	}

	job := &Job{}
	got := baseNames(job.nestedArchives(dir, names, nil, nil))
	want := []string{"vol.part1.rar", "movie.rar", "lone.r00", zipName}

	if !sameNames(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}

	job.Include = []string{zipSuffix}
	got = baseNames(job.nestedArchives(dir, names, nil, nil))

	if !sameNames(got, []string{zipName}) {
		t.Fatalf("include = %v", got)
	}

	job = &Job{Exclude: []string{zipSuffix}}
	got = baseNames(job.nestedArchives(dir, names, []string{filepath.Join(dir, zipName)}, nil))

	if slices.Contains(got, zipName) || slices.Contains(got, "vol.part2.rar") {
		t.Fatalf("exclude/skip = %v", got)
	}
}

func TestNestedArchivesSkipInMovedFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mkdir(t, filepath.Join(dir, "sub"))
	writeFile(t, filepath.Join(dir, "sub", "copied.zip"), "x")
	writeFile(t, filepath.Join(dir, "sub", "new.zip"), "x")

	job := &Job{SquashRoot: true}
	got := baseNames(job.nestedArchives(dir, []string{"sub"}, []string{"sub/copied.zip"}, nil))

	if !sameNames(got, []string{"new.zip"}) {
		t.Fatalf("names = %v", got)
	}
}

func TestParseJobRecurse(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "job.toml")
	writeFile(t, path, "paths = ['/tmp/a']\nrecurse = true\n")

	jobs, err := ParseJobs([]string{path})
	if err != nil || len(jobs) != 1 || !jobs[0].Recurse {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
}

type namedFile struct {
	name string
	body []byte
}

func zipBytes(t *testing.T, name string, body []byte) []byte {
	t.Helper()

	var buf bytes.Buffer

	writeZipTo(t, &buf, []namedFile{{name, body}})

	return buf.Bytes()
}

func writeZip(t *testing.T, path, name string, body []byte) {
	t.Helper()
	writeZipFiles(t, path, []namedFile{{name, body}})
}

func writeZipFiles(t *testing.T, path string, files []namedFile) {
	t.Helper()

	file, err := os.Create(path) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}

	writeZipTo(t, file, files)

	err = file.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func writeZipTo(t *testing.T, file io.Writer, files []namedFile) {
	t.Helper()

	writer := zip.NewWriter(file)

	for _, item := range files {
		entry, err := writer.Create(item.name)
		if err != nil {
			t.Fatal(err)
		}

		_, err = entry.Write(item.body)
		if err != nil {
			t.Fatal(err)
		}
	}

	err := writer.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path string, want bool) {
	t.Helper()

	_, err := os.Stat(path)
	if (err == nil) != want {
		t.Errorf("%s: exists = %v, want %v", path, err == nil, want)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()

	err := os.MkdirAll(path, 0o750)
	if err != nil {
		t.Fatal(err)
	}
}

func writeTar(t *testing.T, path, name string, body []byte) {
	t.Helper()
	writeTarFiles(t, path, []namedFile{{name, body}})
}

// writeTarFiles writes a name that ends in a slash as a folder.
func writeTarFiles(t *testing.T, path string, files []namedFile) {
	t.Helper()

	file, err := os.Create(path) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}

	writer := tar.NewWriter(file)

	for _, item := range files {
		header := &tar.Header{Name: item.name, Mode: 0o644, Size: int64(len(item.body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(item.name, "/") {
			header.Mode, header.Typeflag = 0o755, tar.TypeDir
		}

		err = writer.WriteHeader(header)
		if err != nil {
			t.Fatal(err)
		}

		_, err = writer.Write(item.body)
		if err != nil {
			t.Fatal(err)
		}
	}

	err = writer.Close()
	if err != nil {
		t.Fatal(err)
	}

	err = file.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func baseNames(paths []string) []string {
	names := make([]string, len(paths))
	for idx, path := range paths {
		names[idx] = filepath.Base(path)
	}

	return names
}

func sameNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}

	for _, name := range want {
		if !slices.Contains(got, name) {
			return false
		}
	}

	return true
}
