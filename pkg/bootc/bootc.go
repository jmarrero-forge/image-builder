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
