package bootc

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbuild/image-builder/internal/common"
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

func TestReadSetupRootVar(t *testing.T) {
	for _, tc := range []struct {
		Name   string
		Conf   *string
		Link   string
		Var    SetupRootVar
		ErrMsg string
	}{
		{Name: "dangling symlink", Link: "missing"},
		{Name: "absolute symlink within the root", Link: "/usr/share/conf.toml", Var: SetupRootVar{Mount: "none"}},
		{Name: "empty", Conf: common.ToPtr("")},
		{Name: "etc only", Conf: common.ToPtr("[etc]\ntransient = true\n")},
		{Name: "none", Conf: common.ToPtr("[var]\nmount = \"none\"\n"), Var: SetupRootVar{Mount: "none"}},
		{Name: "root is none", Conf: common.ToPtr("[var]\nmount = \"root\"\n"), Var: SetupRootVar{Mount: "none"}},
		{Name: "bind", Conf: common.ToPtr("[var]\nmount = \"bind\"\n"), Var: SetupRootVar{Mount: "bind"}},
		{Name: "volatile is transient", Conf: common.ToPtr("[var]\nmount = \"volatile\"\n"), Var: SetupRootVar{Mount: "transient"}},
		{Name: "transient", Conf: common.ToPtr("[var]\ntransient = true\n"), Var: SetupRootVar{Transient: true}},
		{Name: "unknown mount", Conf: common.ToPtr("[var]\nmount = \"tmpfs\"\n"), ErrMsg: `unknown [var] mount type "tmpfs"`},
		{Name: "not toml", Conf: common.ToPtr("[var\n"), ErrMsg: "cannot parse /usr/lib/composefs/setup-root-conf.toml"},
	} {
		t.Run(tc.Name, func(t *testing.T) {
			root := fstest.MapFS{}
			if tc.Conf != nil {
				root[composefsSetupRootConf] = &fstest.MapFile{Data: []byte(*tc.Conf)}
			}
			if tc.Link != "" {
				root[composefsSetupRootConf] = &fstest.MapFile{Data: []byte(tc.Link), Mode: fs.ModeSymlink}
				root["usr/share/conf.toml"] = &fstest.MapFile{Data: []byte("[var]\nmount = \"none\"\n")}
			}
			v, err := readSetupRootVar(root)
			if tc.ErrMsg != "" {
				assert.ErrorContains(t, err, tc.ErrMsg)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.Var, v)
		})
	}
}

func TestCheckVarFilesystem(t *testing.T) {
	const (
		bound    = "bootc's composefs initramfs mounts its own /var over it (bind, from /usr/lib/composefs/setup-root-conf.toml)"
		overlaid = "mounts its own /var over it (overlay, from"
		trans    = "mounts its own /var over it (transient, from"
		tmpfs    = "the kernel command line has systemd.volatile=state, with which systemd mounts a tmpfs on /var"
	)
	for _, tc := range []struct {
		Name   string
		Var    SetupRootVar
		Kargs  []string
		ErrMsg string
	}{
		{Name: "default", ErrMsg: bound},
		{Name: "none", Var: SetupRootVar{Mount: "none"}},
		{Name: "bind", Var: SetupRootVar{Mount: "bind"}, ErrMsg: bound},
		{Name: "overlay", Var: SetupRootVar{Mount: "overlay"}, ErrMsg: overlaid},
		{Name: "transient", Var: SetupRootVar{Transient: true}, ErrMsg: trans},
		{Name: "transient beats volatile", Var: SetupRootVar{Transient: true}, Kargs: []string{"systemd.volatile=overlay"}, ErrMsg: trans},
		{Name: "volatile overlay implies none", Kargs: []string{"rw", "systemd.volatile=overlay"}},
		{Name: "volatile overlay doesn't override a mount type", Var: SetupRootVar{Mount: "bind"}, Kargs: []string{"systemd.volatile=overlay"}, ErrMsg: bound},
		{Name: "volatile in one string", Kargs: []string{"quiet systemd.volatile=overlay"}},
		// bootc's initramfs takes the first occurrence, systemd the last
		{Name: "bootc takes the first volatile", Kargs: []string{"systemd.volatile=overlay", "systemd.volatile=yes"}},
		{Name: "systemd takes the last volatile", Var: SetupRootVar{Mount: "none"}, Kargs: []string{"systemd.volatile=overlay", "systemd.volatile=state"}, ErrMsg: tmpfs},
		{Name: "systemd ignores an earlier state", Var: SetupRootVar{Mount: "none"}, Kargs: []string{"systemd.volatile=state", "systemd.volatile=no"}},
		{Name: "volatile yes isn't overlay", Kargs: []string{"systemd.volatile=yes"}, ErrMsg: bound},
		{Name: "volatile state", Var: SetupRootVar{Mount: "none"}, Kargs: []string{"systemd.volatile=state"}, ErrMsg: tmpfs},
		{Name: "other kargs", Kargs: []string{"systemd.volatiles=overlay", "xsystemd.volatile=overlay"}, ErrMsg: bound},
	} {
		t.Run(tc.Name, func(t *testing.T) {
			err := tc.Var.CheckVarFilesystem(tc.Kargs)
			if tc.ErrMsg != "" {
				assert.ErrorContains(t, err, tc.ErrMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestKargValue(t *testing.T) {
	kargs := []string{"rw systemd.volatile=overlay", "systemd.volatile=state", "quiet", "my-key=1", "my_key=2"}
	for _, tc := range []struct {
		key   string
		last  bool
		value string
		found bool
	}{
		{key: "systemd.volatile", value: "overlay", found: true},
		{key: "systemd.volatile", last: true, value: "state", found: true},
		// "-" and "_" are the same in keys
		{key: "my_key", value: "1", found: true},
		{key: "my-key", last: true, value: "2", found: true},
		{key: "quiet", value: "", found: true},
		{key: "missing"},
	} {
		value, found := kargValue(kargs, tc.key, tc.last)
		assert.Equal(t, tc.value, value, "%s last=%v", tc.key, tc.last)
		assert.Equal(t, tc.found, found, "%s last=%v", tc.key, tc.last)
	}
}
