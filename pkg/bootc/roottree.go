package bootc

import (
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// RootTree lists the directories and symlinks of a container's root
// filesystem outside the trees that bootc and systemd manage (see
// rootTreeSkip), to check at manifest time, after the container is gone,
// that a filesystem can be mounted on them at boot.
type RootTree struct {
	// Absolute paths of the directories, sorted, without symlinks on their path
	Dirs []string
	// Absolute paths of the symlinks, and their targets
	Symlinks map[string]string
	// Directories whose content wasn't listed, because of the depth or
	// size limits
	Unlisted []string
	// Whether the container's root was listed at all; without a listing,
	// no mountpoint can be checked
	Listed bool
}

const (
	// rootTreeMaxDepth bounds the depth of the directories listed
	rootTreeMaxDepth = 4
	// rootTreeMaxDirs bounds the number of directories listed
	rootTreeMaxDirs = 4096
)

// rootTreeSkip are the top-level directories that RootTree doesn't list:
// the composefs image's /usr, /etc and /var, which bootc mounts or binds
// itself, /boot and /sysroot, which bootc manages, and the API filesystems
// that systemd mounts.
var rootTreeSkip = []string{"boot", "dev", "etc", "proc", "run", "sys", "sysroot", "usr", "var"}

// readRootTree lists the container's root filesystem for a RootTree, without
// following symlinks.
func readRootTree(root fs.FS) (RootTree, error) {
	tree := RootTree{Symlinks: map[string]string{}, Listed: true}
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth >= rootTreeMaxDepth {
			tree.Unlisted = append(tree.Unlisted, "/"+dir)
			return nil
		}
		entries, err := fs.ReadDir(root, dir)
		if err != nil {
			return fmt.Errorf("cannot list /%s in the container: %w", strings.TrimPrefix(dir, "."), err)
		}
		for _, entry := range entries {
			if dir == "." && slices.Contains(rootTreeSkip, entry.Name()) {
				continue
			}
			// regular files can't be mountpoints, and need no lstat
			if !entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 {
				continue
			}
			name := path.Join(dir, entry.Name())
			fi, err := fs.Lstat(root, name)
			if err != nil {
				return fmt.Errorf("cannot check /%s in the container: %w", name, err)
			}
			switch {
			case fi.Mode()&fs.ModeSymlink != 0:
				target, err := fs.ReadLink(root, name)
				if err != nil {
					return fmt.Errorf("cannot read the symlink /%s in the container: %w", name, err)
				}
				tree.Symlinks["/"+name] = target
			case fi.IsDir():
				// a hard bound: the rest of this directory is unlisted
				if len(tree.Dirs) >= rootTreeMaxDirs {
					tree.Unlisted = append(tree.Unlisted, "/"+strings.TrimPrefix(dir, "."))
					return nil
				}
				tree.Dirs = append(tree.Dirs, "/"+name)
				if err := walk(name, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(".", 0); err != nil {
		return RootTree{}, err
	}
	slices.Sort(tree.Dirs)
	return tree, nil
}

// CheckMountpoint returns an error if a filesystem can't be mounted at
// mountpoint at boot on a read-only root: it must be a directory of the
// image, and systemd doesn't mount through symlinks. A mountpoint below a
// directory whose content wasn't listed, or in a tree that wasn't listed at
// all, can't be checked, and passes.
func (t RootTree) CheckMountpoint(mountpoint string) error {
	if !t.Listed {
		return nil
	}
	p := "/"
	for _, comp := range strings.Split(strings.Trim(path.Clean(mountpoint), "/"), "/") {
		if slices.Contains(t.Unlisted, p) {
			return nil
		}
		p = path.Join(p, comp)
		if target, ok := t.Symlinks[p]; ok {
			return fmt.Errorf("%s is a symlink to %s in the container image; use the path it points to instead", p, target)
		}
		if _, found := slices.BinarySearch(t.Dirs, p); !found {
			return fmt.Errorf("%s doesn't exist in the container image, whose root filesystem is read-only at boot; create the directory in the image", p)
		}
	}
	return nil
}
