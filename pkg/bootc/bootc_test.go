package bootc

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultsToComposefs(t *testing.T) {
	const (
		setupRoot    = "usr/lib/composefs/setup-root-conf.toml"
		prepRoot     = "usr/lib/ostree/prepare-root.conf"
		prepRootEtc  = "etc/ostree/prepare-root.conf"
		unrelatedCfg = "usr/lib/bootc/install/00-defaults.toml"
	)
	for _, tc := range []struct {
		Name      string
		Files     []string
		Links     map[string]string
		Composefs bool
	}{
		{Name: "neither", Files: nil},
		{Name: "unrelated", Files: []string{unrelatedCfg}},
		{Name: "ostree", Files: []string{prepRoot}},
		{Name: "ostree in etc", Files: []string{prepRootEtc}},
		{Name: "composefs-native", Files: []string{setupRoot}, Composefs: true},
		{Name: "composefs-native with config", Files: []string{setupRoot, unrelatedCfg}, Composefs: true},
		{Name: "both", Files: []string{setupRoot, prepRoot}},
		{Name: "both, ostree in etc", Files: []string{setupRoot, prepRootEtc}},
		// bootc doesn't follow the setup-root configuration symlink, and
		// opens prepare-root.conf, so follows its symlinks within the root
		{Name: "dangling setup-root symlink", Links: map[string]string{setupRoot: "missing"}, Composefs: true},
		{Name: "prepare-root symlink", Files: []string{setupRoot, "usr/share/prep.conf"}, Links: map[string]string{prepRoot: "../../share/prep.conf"}},
		{Name: "absolute prepare-root symlink", Files: []string{setupRoot, "usr/share/prep.conf"}, Links: map[string]string{prepRootEtc: "/usr/share/prep.conf"}},
		{Name: "chained prepare-root symlinks", Files: []string{setupRoot, "usr/share/prep.conf"}, Links: map[string]string{prepRootEtc: "/usr/lib/ostree/prepare-root.conf", prepRoot: "/usr/share/prep.conf"}},
		{Name: "dangling prepare-root symlink", Files: []string{setupRoot}, Links: map[string]string{prepRoot: "/missing"}, Composefs: true},
	} {
		t.Run(tc.Name, func(t *testing.T) {
			root := fstest.MapFS{}
			for _, f := range tc.Files {
				// both files are markers even when empty
				root[f] = &fstest.MapFile{}
			}
			for link, target := range tc.Links {
				root[link] = &fstest.MapFile{Data: []byte(target), Mode: fs.ModeSymlink}
			}
			composefs, err := defaultsToComposefs(root)
			require.NoError(t, err)
			assert.Equal(t, tc.Composefs, composefs)
		})
	}
}

func TestDefaultsToComposefsSymlinkLoop(t *testing.T) {
	root := fstest.MapFS{
		composefsSetupRootConf:    &fstest.MapFile{},
		ostreePrepareRootConfs[0]: &fstest.MapFile{Data: []byte("prepare-root.conf"), Mode: fs.ModeSymlink},
	}
	_, err := defaultsToComposefs(root)
	assert.ErrorContains(t, err, "too many levels of symbolic links")
}
