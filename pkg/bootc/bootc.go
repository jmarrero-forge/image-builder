// Package bootc handles resolving information from bootc-based containers for
// generating manifests for bootc-derived images.
package bootc

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/osbuild/image-builder/pkg/bib/osinfo"
)

// ContainerType is the boot artifact type reported by bootc container inspect.
type ContainerType string

const (
	ContainerTypeAboot    ContainerType = "aboot"
	ContainerTypeAbootEFI ContainerType = "aboot-efi"
)

// IsAboot reports whether the type describes an aboot partition payload.
func (t ContainerType) IsAboot() bool {
	return t == ContainerTypeAboot || t == ContainerTypeAbootEFI
}

// IsAbootEFI reports whether the aboot payload requires an ESP for ukiboot.
func (t ContainerType) IsAbootEFI() bool {
	return t == ContainerTypeAbootEFI
}

// Info contains all the information from the bootc container that is
// required to create a manifest for a bootc-based image.
type Info struct {
	// The name of the container image that generated the info
	Imgref string

	// The container image ID
	ImageID string

	// Information related to the OS in the container
	OSInfo *osinfo.Info

	// The container's hardware architecture
	Arch string

	// The default root filesystem from the container's bootc config
	DefaultRootFs string

	// The size of the container image
	Size uint64

	// Is the container using a unified kernel?
	UnifiedKernel bool

	// The boot artifact type reported by the container.
	ContainerType ContainerType

	// Is the container composefs-native, so that "bootc install" uses the
	// composefs backend for it rather than ostree?
	Composefs bool

	// How bootc's composefs initramfs mounts /var, from the setup-root
	// configuration of a composefs-native container
	ComposefsVar SetupRootVar

	// The kernel arguments in the container's /usr/lib/bootc/kargs.d, for
	// its architecture, as "bootc container inspect" lists them
	Kargs []string

	// Does the container's bootc initialize filesystems mounted at /var
	// (and below) during "bootc install to-filesystem"?
	InstallVarMounts bool

	// Can the container's bootc skip seeding /var during "bootc install
	// to-filesystem" (--defer-var)?
	InstallDeferVar bool

	// What bootloader should be passed?
	Bootloader *string

	// The directories of a composefs-native container's read-only root
	// filesystem that a filesystem could be mounted on
	RootTree RootTree `json:"-" yaml:"-"`
}

// setInstallFeatures records which of the features listed by the container's
// "bootc --version" are used for "bootc install to-filesystem".
func (i *Info) setInstallFeatures(features []string) {
	i.InstallVarMounts = slices.Contains(features, InstallFeatureVarMounts)
	i.InstallDeferVar = slices.Contains(features, InstallFeatureDeferVar)
}

// composefsSetupRootConf is the configuration of bootc's composefs initramfs.
// An image that ships it, even empty, is meant for the composefs backend.
const composefsSetupRootConf = "usr/lib/composefs/setup-root-conf.toml"

// ostreePrepareRootConfs are the configurations of ostree's initramfs, which
// an image needs to be installed with the ostree backend.
var ostreePrepareRootConfs = []string{
	"usr/lib/ostree/prepare-root.conf",
	"etc/ostree/prepare-root.conf",
}

// maxSymlinks bounds the symlinks followed to resolve a path in the container.
const maxSymlinks = 40

// lstatInRoot returns the file info of name in the container's root
// filesystem without following a final symlink, or nil if it doesn't exist.
func lstatInRoot(root fs.FS, name string) (fs.FileInfo, error) {
	fi, err := fs.Lstat(root, name)
	switch {
	case err == nil:
		return fi, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	default:
		return nil, fmt.Errorf("cannot check for /%s in the container: %w", name, err)
	}
}

// resolveInRoot follows the symlinks of name within the container's root
// filesystem: an absolute target is relative to the container's root, not the
// host's. It returns the resolved name, and whether that exists.
func resolveInRoot(root fs.FS, name string) (string, bool, error) {
	for range maxSymlinks {
		fi, err := lstatInRoot(root, name)
		if err != nil || fi == nil {
			return name, false, err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			return name, true, nil
		}
		target, err := fs.ReadLink(root, name)
		if err != nil {
			return name, false, fmt.Errorf("cannot read the symlink /%s in the container: %w", name, err)
		}
		if !path.IsAbs(target) {
			target = path.Join("/", path.Dir(name), target)
		}
		name = strings.TrimPrefix(path.Clean(target), "/")
		if name == "" {
			name = "."
		}
	}
	return name, false, fmt.Errorf("cannot resolve /%s in the container: too many levels of symbolic links", name)
}

// existsInRoot returns whether name exists in the container's root
// filesystem, following symlinks within that root (see resolveInRoot).
func existsInRoot(root fs.FS, name string) (bool, error) {
	_, exists, err := resolveInRoot(root, name)
	return exists, err
}

// defaultsToComposefs returns whether "bootc install" uses the composefs
// backend for the image with the given root filesystem without being asked
// to: it ships the composefs setup-root configuration, and no ostree
// prepare-root.conf, without which it can't be installed with ostree. An image
// with both still defaults to ostree. This is bootc's own rule, see
// bootc-installation(7), with its semantics for symlinks: the setup-root
// configuration counts even as a dangling symlink, while prepare-root.conf is
// opened, so only counts if it resolves to a file.
func defaultsToComposefs(root fs.FS) (bool, error) {
	fi, err := lstatInRoot(root, composefsSetupRootConf)
	if err != nil || fi == nil {
		return false, err
	}
	for _, conf := range ostreePrepareRootConfs {
		ostree, err := existsInRoot(root, conf)
		if err != nil || ostree {
			return false, err
		}
	}
	return true, nil
}

// SetupRootVar is the [var] section of the setup-root configuration, which
// says how bootc's composefs initramfs mounts /var; see
// bootc-setup-root-conf(5).
type SetupRootVar struct {
	// The mount type: none, bind, overlay or transient, or empty if unset
	Mount string
	// Whether /var is transient when no mount type is set
	Transient bool
}

// The [var] mount types of the setup-root configuration, and their aliases.
const (
	setupRootMountNone      = "none"
	setupRootMountBind      = "bind"
	setupRootMountOverlay   = "overlay"
	setupRootMountTransient = "transient"
)

var setupRootMountAliases = map[string]string{
	setupRootMountNone:      setupRootMountNone,
	"root":                  setupRootMountNone,
	setupRootMountBind:      setupRootMountBind,
	setupRootMountOverlay:   setupRootMountOverlay,
	setupRootMountTransient: setupRootMountTransient,
	"volatile":              setupRootMountTransient,
}

// readSetupRootVar reads the [var] section of the container's setup-root
// configuration, following symlinks within the container's root as dracut
// does when it copies the file into the initramfs. A missing file (such as a
// dangling symlink) means the defaults.
func readSetupRootVar(root fs.FS) (SetupRootVar, error) {
	name, exists, err := resolveInRoot(root, composefsSetupRootConf)
	if err != nil || !exists {
		return SetupRootVar{}, err
	}
	data, err := fs.ReadFile(root, name)
	if err != nil {
		return SetupRootVar{}, fmt.Errorf("cannot read /%s in the container: %w", composefsSetupRootConf, err)
	}
	var conf struct {
		Var struct {
			Mount     *string `toml:"mount"`
			Transient bool    `toml:"transient"`
		} `toml:"var"`
	}
	if _, err := toml.Decode(string(data), &conf); err != nil {
		return SetupRootVar{}, fmt.Errorf("cannot parse /%s in the container: %w", composefsSetupRootConf, err)
	}
	v := SetupRootVar{Transient: conf.Var.Transient}
	if conf.Var.Mount != nil {
		mount, ok := setupRootMountAliases[*conf.Var.Mount]
		if !ok {
			return SetupRootVar{}, fmt.Errorf("cannot parse /%s in the container: unknown [var] mount type %q", composefsSetupRootConf, *conf.Var.Mount)
		}
		v.Mount = mount
	}
	return v, nil
}

// kargValue returns the value of the kernel argument key=value in kargs, of
// its first occurrence as bootc's initramfs reads it (linux-kernel-cmdline's
// find), or of its last one as systemd does (proc_cmdline_get_key). Both
// treat "-" and "_" in the key as the same. Each element of kargs may hold
// several space-separated arguments. A bare key has an empty value.
func kargValue(kargs []string, key string, last bool) (string, bool) {
	normalize := func(k string) string { return strings.ReplaceAll(k, "-", "_") }
	var value string
	var found bool
	for _, karg := range kargs {
		for _, arg := range strings.Fields(karg) {
			k, v, _ := strings.Cut(arg, "=")
			if normalize(k) != normalize(key) {
				continue
			}
			if !last {
				return v, true
			}
			value, found = v, true
		}
	}
	return value, found
}

// systemdVolatileKarg makes /var (state) or the whole root (overlay) volatile.
const systemdVolatileKarg = "systemd.volatile"

// CheckVarFilesystem returns an error saying why a filesystem mounted on /var
// itself at boot would not be what /var shows, given the kernel command line,
// or nil if it would be. bootc's composefs initramfs bind-mounts its state
// directory over /var (or mounts an overlay there) unless the setup-root
// configuration says "none", which systemd.volatile=state or =overlay also
// imply when no mount type is set. systemd.volatile=state additionally has
// systemd mount a tmpfs on /var.
func (v SetupRootVar) CheckVarFilesystem(kargs []string) error {
	if volatile, _ := kargValue(kargs, systemdVolatileKarg, true); volatile == "state" {
		return fmt.Errorf("the kernel command line has %s=state, with which systemd mounts a tmpfs on /var", systemdVolatileKarg)
	}
	volatile, _ := kargValue(kargs, systemdVolatileKarg, false)
	mount := v.Mount
	if mount == "" {
		switch {
		case v.Transient:
			mount = setupRootMountTransient
		case volatile == "overlay":
			mount = setupRootMountNone
		default:
			mount = setupRootMountBind
		}
	}
	if mount != setupRootMountNone {
		return fmt.Errorf("bootc's composefs initramfs mounts its own /var over it (%s, from /%s)", mount, composefsSetupRootConf)
	}
	return nil
}
