package bootc

import (
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadRootTree(t *testing.T) {
	dir := &fstest.MapFile{Mode: fs.ModeDir | 0755}
	link := func(target string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(target), Mode: fs.ModeSymlink}
	}
	root := fstest.MapFS{
		"data":            dir,
		"data/sub":        dir,
		"data/file":       &fstest.MapFile{},
		"deep/a/b/c/d/e":  dir,
		"home":            link("var/home"),
		"opt":             link("var/opt"),
		"tmp":             dir,
		"usr/lib/foo":     dir,
		"etc/foo":         dir,
		"var/lib":         dir,
		"sysroot/ostree":  dir,
		"boot/efi":        dir,
		"proc":            dir,
		"data/sub/linked": link("/usr/share"),
	}
	tree, err := readRootTree(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"/data", "/data/sub", "/deep", "/deep/a", "/deep/a/b", "/deep/a/b/c", "/tmp"}, tree.Dirs)
	assert.Equal(t, map[string]string{"/home": "var/home", "/opt": "var/opt", "/data/sub/linked": "/usr/share"}, tree.Symlinks)
	assert.Equal(t, []string{"/deep/a/b/c"}, tree.Unlisted)
	assert.True(t, tree.Listed)
}

func TestReadRootTreeMaxDirs(t *testing.T) {
	root := fstest.MapFS{}
	for i := range rootTreeMaxDirs + 10 {
		root[fmt.Sprintf("d%05d", i)] = &fstest.MapFile{Mode: fs.ModeDir | 0755}
	}
	tree, err := readRootTree(root)
	require.NoError(t, err)
	assert.Len(t, tree.Dirs, rootTreeMaxDirs)
	assert.Equal(t, []string{"/"}, tree.Unlisted)
	// past the bound, nothing can be checked
	assert.NoError(t, tree.CheckMountpoint("/d99999"))
}

func TestRootTreeNotListed(t *testing.T) {
	assert.NoError(t, RootTree{}.CheckMountpoint("/missing"))
}

func TestRootTreeCheckMountpoint(t *testing.T) {
	tree := RootTree{
		Dirs:     []string{"/data", "/data/sub", "/deep", "/deep/a", "/tmp"},
		Symlinks: map[string]string{"/home": "var/home", "/data/link": "sub"},
		Unlisted: []string{"/deep/a"},
		Listed:   true,
	}
	for _, tc := range []struct {
		mountpoint string
		err        string
	}{
		{mountpoint: "/data"},
		{mountpoint: "/data/sub"},
		{mountpoint: "/tmp/"},
		{mountpoint: "/deep/a/unlisted/below"},
		{mountpoint: "/missing", err: "/missing doesn't exist in the container image, whose root filesystem is read-only at boot; create the directory in the image"},
		{mountpoint: "/data/missing", err: "/data/missing doesn't exist in the container image"},
		{mountpoint: "/deep/missing", err: "/deep/missing doesn't exist in the container image"},
		{mountpoint: "/home", err: "/home is a symlink to var/home in the container image; use the path it points to instead"},
		{mountpoint: "/home/user", err: "/home is a symlink to var/home"},
		{mountpoint: "/data/link", err: "/data/link is a symlink to sub"},
	} {
		t.Run(tc.mountpoint, func(t *testing.T) {
			err := tree.CheckMountpoint(tc.mountpoint)
			if tc.err != "" {
				assert.ErrorContains(t, err, tc.err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
