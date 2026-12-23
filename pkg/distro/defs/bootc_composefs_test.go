package defs

import (
	"testing"

	"github.com/osbuild/blueprint/pkg/blueprint"
	"github.com/stretchr/testify/assert"

	"github.com/osbuild/image-builder/internal/common"
	"github.com/osbuild/image-builder/pkg/bootc"
	"github.com/osbuild/image-builder/pkg/datasizes"
	"github.com/osbuild/image-builder/pkg/disk"
	"github.com/osbuild/image-builder/pkg/distro"
	"github.com/osbuild/image-builder/pkg/osbuild"
)

func TestComposefsMountpoints(t *testing.T) {
	plain := func(mountpoints ...string) *blueprint.Customizations {
		var parts []blueprint.PartitionCustomization
		for _, mountpoint := range append([]string{"/"}, mountpoints...) {
			parts = append(parts, blueprint.PartitionCustomization{
				Type:                         "plain",
				MinSize:                      1 * datasizes.GiB,
				FilesystemTypedCustomization: blueprint.FilesystemTypedCustomization{Mountpoint: mountpoint, FSType: "xfs"},
			})
		}
		return &blueprint.Customizations{Disk: &blueprint.DiskCustomization{Partitions: parts}}
	}
	tree := bootc.RootTree{
		Dirs:     []string{"/data", "/srv2"},
		Symlinks: map[string]string{"/home": "var/home"},
		Listed:   true,
	}
	const prefix = "with this container image, which is installed with the composefs backend: "

	for _, tc := range []struct {
		name        string
		ostree      bool
		unified     bool
		mountpoint  string
		mountpoints []string
		mountNone   bool
		notListed   bool
		expectErr   string
	}{
		{name: "existing", mountpoint: "/data"},
		{name: "below var", mountpoint: "/var/lib/data"},
		{name: "missing", mountpoint: "/missing", expectErr: "cannot mount a filesystem at /missing " + prefix + "/missing doesn't exist in the container image"},
		{name: "missing, nested", mountpoint: "/data/missing", expectErr: "/data/missing doesn't exist in the container image"},
		// systemd creates the mountpoint on the parent filesystem at boot
		{name: "missing, below another filesystem", mountpoints: []string{"/data", "/data/archive", "/data/archive/old"}},
		{name: "missing parent filesystem", mountpoints: []string{"/missing", "/missing/archive"}, expectErr: "cannot mount a filesystem at /missing " + prefix + "/missing doesn't exist"},
		{name: "reserved below another filesystem", mountpoints: []string{"/data", "/data/x", "/usr/x"}, expectErr: "/usr is mounted by bootc or systemd"},
		{name: "tree not listed", mountpoint: "/missing", notListed: true},
		{name: "symlink", mountpoint: "/home", expectErr: "/home is a symlink to var/home"},
		{name: "usr", mountpoint: "/usr/local", expectErr: "cannot mount a filesystem at /usr/local " + prefix + "/usr is mounted by bootc or systemd"},
		{name: "etc", mountpoint: "/etc", expectErr: "/etc is mounted by bootc or systemd"},
		{name: "sysroot", mountpoint: "/sysroot", expectErr: "/sysroot is mounted by bootc or systemd"},
		{name: "run", mountpoint: "/run/data", expectErr: "/run is mounted by bootc or systemd"},
		{name: "below boot", mountpoint: "/boot/data", expectErr: "bootc manages /boot"},
		{name: "usrlocal is not usr", mountpoint: "/usrlocal", expectErr: "/usrlocal doesn't exist"},
		{name: "missing, mount configuration none", mountpoint: "/missing", mountNone: true},
		{name: "missing on ostree", ostree: true, mountpoint: "/missing"},
		{name: "missing on a UKI", unified: true, mountpoint: "/missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			imgType := NewTestBootcImageType(t, "qcow2")
			bd := imgType.arch.distro.(*BootcDistro)
			bd.composefs = !tc.ostree
			bd.unifiedKernel = tc.unified
			bd.rootTree = tree
			if tc.notListed {
				bd.rootTree = bootc.RootTree{}
			}
			if tc.mountNone {
				bd.sourceInfo.MountConfiguration = common.ToPtr(osbuild.MOUNT_CONFIGURATION_NONE)
			}

			mountpoints := tc.mountpoints
			if tc.mountpoint != "" {
				mountpoints = append(mountpoints, tc.mountpoint)
			}
			bp := &blueprint.Blueprint{Customizations: plain(mountpoints...)}
			_, _, err := imgType.Manifest(bp, distro.ImageOptions{}, nil, common.ToPtr(int64(0)))
			if tc.expectErr != "" {
				assert.ErrorContains(t, err, tc.expectErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// A filesystem without a mountpoint (allowed in disk.yaml) isn't mounted, so
// nothing counts as below it.
func TestComposefsMountpointsWithoutMountpoint(t *testing.T) {
	imgType := NewTestBootcImageType(t, "qcow2")
	bd := imgType.arch.distro.(*BootcDistro)
	bd.composefs = true
	bd.rootTree = bootc.RootTree{Dirs: []string{"/data"}, Listed: true}

	fs := func(mountpoint string) disk.Partition {
		return disk.Partition{Size: 1 * datasizes.GiB, Payload: &disk.Filesystem{Type: "xfs", Mountpoint: mountpoint}}
	}
	pt := &disk.PartitionTable{
		Type:       disk.PT_GPT,
		Partitions: []disk.Partition{fs("/"), fs(""), fs("/data")},
	}
	assert.NoError(t, imgType.checkComposefsMountpoints(pt, osbuild.MOUNT_CONFIGURATION_UNITS))

	pt.Partitions = append(pt.Partitions, fs("/missing"))
	assert.ErrorContains(t, imgType.checkComposefsMountpoints(pt, osbuild.MOUNT_CONFIGURATION_UNITS), "/missing doesn't exist in the container image")
}
