package xt

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golift.io/xtractr"
)

// RAR multipart names, matching xtractr's folder search: only part 1, and
// .r00 only when that folder has no sibling .rar.
var (
	rarHasParts = regexp.MustCompile(`\.part\d+\.rar$`)
	rarPartOne  = regexp.MustCompile(`\.part0*1\.rar$`)
)

// nestedStats is one second pass over the files an extract just wrote.
type nestedStats struct {
	archives int
	size     uint64
	files    int
}

// extractNested extracts archives that the first pass wrote. It runs once:
// an archive packed inside one of those stays packed. A failure is logged
// and the rest of the pass continues. Nested archives are not deleted.
func (j *Job) extractNested(output string, written, skip []string, before []os.FileInfo) nestedStats {
	if name := mergedFolder(output, before); name != "" {
		log.Printf("==> Not extracting nested archives: squash moved files that were already in %s",
			filepath.Join(output, name))

		return nestedStats{}
	}

	archives := j.nestedArchives(output, written, skip, before)
	queued := statAll(archives)
	stats := nestedStats{}

	for idx, archive := range archives {
		// One nested archive can hold a file with the name of another. What is
		// there now came from the second pass, and there is no third.
		if replaced(archive, queued[idx]) {
			log.Printf("==> Not extracting %s: another nested archive replaced it", archive)

			continue
		}

		log.Printf("==> Extracting nested archive (%d/%d): %s", idx+1, len(archives), archive)

		size, count, duration, err := j.extractNestedArchive(archive)
		if err != nil {
			log.Printf("[ERROR] Extracting: %v", err)

			continue
		}

		log.Printf("==> Extracted Archive %s to %s in %v: bytes: %d, files: %d",
			archive, filepath.Dir(archive), duration.Round(time.Millisecond), size, count)

		stats.archives++
		stats.size += size
		stats.files += count
	}

	return stats
}

func statAll(paths []string) []os.FileInfo {
	infos := make([]os.FileInfo, len(paths))
	for idx, path := range paths {
		infos[idx], _ = os.Lstat(path) // nil when it is gone.
	}

	return infos
}

// replaced reports whether path changed since info. An extract writes into the
// file that is there, so it is still the same file and only the contents differ.
func replaced(path string, info os.FileInfo) bool {
	now, err := os.Lstat(path)

	return err != nil || info == nil || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime())
}

// extractNestedArchive extracts one archive into the folder it is already in,
// with the job's passwords, modes, and squash setting.
func (j *Job) extractNestedArchive(archive string) (uint64, int, time.Duration, error) {
	file := &xtractr.XFile{
		FilePath:     archive,
		OutputDir:    filepath.Dir(archive),
		FileMode:     j.FileMode.Mode(),
		DirMode:      j.DirMode.Mode(),
		PreserveMode: j.archiveModes(),
		Passwords:    j.Passwords,
		SquashRoot:   j.SquashRoot,
		Updates:      j.progress,
	}
	file.SetLogger(j)

	start := time.Now()

	size, files, _, err := xtractr.ExtractFile(file)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("archive: %s: %w", archive, err)
	}

	return size, len(files), time.Since(start), nil
}

// foldersIn is the folders directly in the output folder before an extract.
// Squash returns the folders it moved and not the files in them, so those have
// to be searched. A folder that was already there is not: the files written to
// it are in the list by name, and the rest are not from this job.
func foldersIn(dir string) []os.FileInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil // Usually not created yet.
	}

	var folders []os.FileInfo

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		info, err := entry.Info()
		if err == nil {
			// Windows looks up the file ID on the first comparison, by name. Do
			// that now, before squash can put another folder there.
			_ = os.SameFile(info, info)
			folders = append(folders, info)
		}
	}

	return folders
}

// mergedFolder is the folder squash emptied into the output folder, when that
// folder was there before the extract. Squash moves everything in it, and the
// list does not say which files are new. A folder inside it can have the same
// name and take its place, so the name being there is not enough.
func mergedFolder(output string, before []os.FileInfo) string {
	for _, folder := range before {
		info, err := os.Lstat(filepath.Join(output, folder.Name()))
		if os.IsNotExist(err) || (err == nil && !os.SameFile(folder, info)) {
			return folder.Name()
		}
	}

	return ""
}

func (j *Job) suffixExcludes() xtractr.Exclude {
	if len(j.Include) > 0 {
		return xtractr.AllExcept(j.Include...)
	}

	return j.Exclude
}

// nestedArchives resolves the extract's file list the way the library writes
// paths, then keeps the names a folder search would keep. A folder in the list
// is searched only when squash moved it there. See foldersIn.
func (j *Job) nestedArchives(output string, written, skip []string, before []os.FileInfo) []string {
	exclude := j.suffixExcludes()
	siblings := map[string][]string{}
	// Skipped paths start out as seen, so a folder search leaves them too.
	seen := resolveSet(output, skip)
	found := make([]string, 0, len(written))

	for _, name := range written {
		path := resolveWritten(output, name)

		info, err := os.Lstat(path)
		if err != nil {
			continue
		}

		if !info.IsDir() {
			if j.wantArchive(path, info, exclude, siblings, seen) {
				found = append(found, path)
			}

			continue
		}

		if j.SquashRoot && filepath.Dir(path) == filepath.Clean(output) && !containsFile(before, info) {
			found = append(found, j.archivesUnder(path, exclude, siblings, seen)...)
		}
	}

	// A folder search does not go into dot folders.
	return slices.DeleteFunc(found, func(path string) bool { return inDotFolder(output, path) })
}

func inDotFolder(output, path string) bool {
	rel, err := filepath.Rel(output, filepath.Dir(path))
	if err != nil || rel == "." {
		return false
	}

	return slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), func(name string) bool {
		return strings.HasPrefix(name, ".")
	})
}

func containsFile(list []os.FileInfo, info os.FileInfo) bool {
	return slices.ContainsFunc(list, func(item os.FileInfo) bool { return os.SameFile(item, info) })
}

func (j *Job) archivesUnder(
	root string,
	exclude xtractr.Exclude,
	siblings map[string][]string,
	seen map[string]struct{},
) []string {
	var found []string

	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if path == root || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}

		info, infoErr := entry.Info()
		if infoErr != nil {
			return fmt.Errorf("stat %s: %w", path, infoErr)
		}

		if j.wantArchive(path, info, exclude, siblings, seen) {
			found = append(found, path)
		}

		return nil
	})
	if err != nil {
		log.Printf("[ERROR] Reading extracted folder: %v", err)
	}

	return found
}

// wantArchive reports whether path is an archive to extract. It is true once per path.
func (j *Job) wantArchive(
	path string,
	info os.FileInfo,
	exclude xtractr.Exclude,
	siblings map[string][]string,
	seen map[string]struct{},
) bool {
	if _, found := seen[path]; found || !info.Mode().IsRegular() {
		return false
	}

	seen[path] = struct{}{}

	name := strings.ToLower(info.Name())
	if name == "" || name[0] == '.' || exclude.Has(name) {
		return false
	}

	return firstArchive(path, name, siblings)
}

// firstArchive applies the folder search's rules for a name in lower case.
func firstArchive(path, name string, siblings map[string][]string) bool {
	switch {
	case strings.HasSuffix(name, ".rar"):
		return !rarHasParts.MatchString(name) || rarPartOne.MatchString(name)
	case strings.HasSuffix(name, ".r00"):
		return !hasSiblingRar(filepath.Dir(path), name, siblings)
	case strings.HasSuffix(name, ".img"):
		// Raw disk images use this name too. The search reads the signature.
		return len(xtractr.FindCompressedFiles(xtractr.Filter{Path: path})) > 0
	default:
		return xtractr.IsArchiveFile(name)
	}
}

func hasSiblingRar(dir, r00 string, cache map[string][]string) bool {
	names, ok := cache[dir]
	if !ok {
		entries, err := os.ReadDir(dir)
		if err != nil {
			cache[dir] = nil

			return false
		}

		names = make([]string, len(entries))
		for idx, entry := range entries {
			names[idx] = entry.Name()
		}

		cache[dir] = names
	}

	stem := strings.TrimSuffix(strings.TrimSuffix(r00, ".R00"), ".r00") + ".rar"

	for _, name := range names {
		if strings.EqualFold(name, stem) {
			return true
		}
	}

	return false
}

func resolveSet(output string, paths []string) map[string]struct{} {
	set := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}

		set[resolveWritten(output, path)] = struct{}{}
	}

	return set
}

// resolveWritten matches the library: an absolute path already inside output
// is the file that was written. Anything else is a tar member name, joined
// onto the output folder. A tar member name can also be an absolute path inside
// output, and then the joined path is the one that exists.
func resolveWritten(output, path string) string {
	if path == "" {
		return ""
	}

	cleaned := filepath.Clean(filepath.FromSlash(path))
	joined := filepath.Join(output, cleaned)

	if filepath.IsAbs(cleaned) && withinDir(output, cleaned) {
		_, err := os.Lstat(joined)
		if err != nil {
			return cleaned
		}
	}

	return joined
}

func withinDir(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}

	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
