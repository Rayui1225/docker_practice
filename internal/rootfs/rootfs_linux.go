package rootfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// Prepare pins the source before child creation and refuses concurrent use.
func Prepare(path string) (resource *Resource, resultErr error) {
	fd, err := syscall.Open(filepath.Clean(path), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open rootfs: %w", err)
	}
	source := os.NewFile(uintptr(fd), "rootfs-source")
	defer func() {
		if resource == nil {
			resultErr = errors.Join(resultErr, source.Close())
		}
	}()
	info, err := source.Stat()
	if err != nil {
		return nil, err
	}
	hostRoot, err := os.Stat("/")
	if err != nil {
		return nil, err
	}
	if os.SameFile(info, hostRoot) {
		return nil, fmt.Errorf("rootfs must not be the host root")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("rootfs is in use or cannot be locked: %w", err)
	}
	for _, name := range []string{"proc", "dev", "tmp"} {
		file, err := openDirectory(fd, name)
		if err != nil {
			return nil, fmt.Errorf("rootfs %s must be a real directory: %w", name, err)
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	return &Resource{Source: source}, nil
}

func openDirectory(parent int, name string) (*os.File, error) {
	fd, err := syscall.Openat(parent, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func fdPath(file *os.File) string { return "/proc/self/fd/" + strconv.Itoa(int(file.Fd())) }

func mountAt(root *os.File, name, kind string, flags uintptr, data string) error {
	target, err := openDirectory(int(root.Fd()), name)
	if err != nil {
		return fmt.Errorf("open mount target %s: %w", name, err)
	}
	defer target.Close()
	if err := syscall.Mount(kind, fdPath(target), kind, flags, data); err != nil {
		return fmt.Errorf("mount %s: %w", name, err)
	}
	return nil
}

// Enter mounts and pivots only inside a new PID/mount namespace. Private
// propagation must already be set. Source ownership transfers to this call.
// afterStep is nil in production and supplies integration failure injection.
func Enter(source *os.File, sourcePath string, afterStep func(string) error) error {
	defer source.Close()
	if os.Getpid() != 1 {
		return fmt.Errorf("rootfs Enter requires namespace PID 1")
	}
	step := func(name string) error {
		if afterStep != nil {
			return afterStep(name)
		}
		return nil
	}
	// Non-recursive bind deliberately excludes any nested source mounts.
	info, err := source.Stat()
	if err != nil || !info.IsDir() {
		return fmt.Errorf("rootfs source descriptor is not a directory: %v", err)
	}
	// The inherited FD pins a mount in the parent's namespace. Reopen inside
	// this namespace, then verify inode identity before using the pinned copy.
	childFD, err := syscall.Open(filepath.Clean(sourcePath), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("reopen rootfs in child namespace: %w", err)
	}
	childSource := os.NewFile(uintptr(childFD), "child-rootfs-source")
	defer childSource.Close()
	childInfo, err := childSource.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, childInfo) {
		return fmt.Errorf("rootfs identity changed after parent opened it")
	}
	if err := source.Close(); err != nil {
		return err
	}
	// The source is now pinned in this namespace before hiding host /tmp.
	// Workspace data lives solely in a private tmpfs, including on parent death.
	tmpFD, err := syscall.Open("/tmp", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open private workspace target: %w", err)
	}
	tmp := os.NewFile(uintptr(tmpFD), "workspace-target")
	err = syscall.Mount("tmpfs", fdPath(tmp), "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=700,size=1m")
	closeErr := tmp.Close()
	if err != nil {
		return errors.Join(fmt.Errorf("workspace mount: %w", err), closeErr)
	}
	if closeErr != nil {
		return closeErr
	}
	const workspace = "/tmp/gocontainer-m2-root"
	if err := os.Mkdir(workspace, 0o700); err != nil {
		return fmt.Errorf("create private workspace: %w", err)
	}
	if err := step("workspace"); err != nil {
		return err
	}
	if err := syscall.Mount(fdPath(childSource), workspace, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("rootfs bind: %w", err)
	}
	if err := childSource.Close(); err != nil {
		return err
	}
	if err := step("bind"); err != nil {
		return err
	}
	fd, err := syscall.Open(workspace, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open new root: %w", err)
	}
	root := os.NewFile(uintptr(fd), "mounted-root")
	defer root.Close()
	if err := mountAt(root, "proc", "proc", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return err
	}
	if err := step("proc"); err != nil {
		return err
	}
	if err := mountAt(root, "tmp", "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, "mode=1777,size=16m"); err != nil {
		return err
	}
	if err := step("tmp"); err != nil {
		return err
	}
	if err := mountAt(root, "dev", "tmpfs", syscall.MS_NOSUID|syscall.MS_NOEXEC, "mode=755,size=1m"); err != nil {
		return err
	}
	if err := makeDevices(root); err != nil {
		return err
	}
	if err := step("dev"); err != nil {
		return err
	}
	if err := root.Close(); err != nil {
		return err
	}
	if err := os.Chdir(workspace); err != nil {
		return fmt.Errorf("chdir new root: %w", err)
	}
	if err := syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := step("pivot"); err != nil {
		return err
	}
	if err := syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("detach oldroot: %w", err)
	}
	if err := os.Chdir("/"); err != nil {
		return fmt.Errorf("chdir /: %w", err)
	}
	return step("oldroot-detach")
}

func makeDevices(root *os.File) error {
	dev, err := openDirectory(int(root.Fd()), "dev")
	if err != nil {
		return err
	}
	defer dev.Close()
	for _, device := range []struct {
		name  string
		minor int
	}{{"null", 3}, {"zero", 5}, {"full", 7}, {"random", 8}, {"urandom", 9}} {
		if err := syscall.Mknodat(int(dev.Fd()), device.name, syscall.S_IFCHR|0o666, 1<<8|device.minor); err != nil {
			return fmt.Errorf("mknod %s: %w", device.name, err)
		}
		if err := syscall.Fchmodat(int(dev.Fd()), device.name, 0o666, 0); err != nil {
			return err
		}
	}
	devRoot, err := os.OpenRoot(fdPath(dev))
	if err != nil {
		return err
	}
	defer devRoot.Close()
	for _, link := range []struct{ name, target string }{{"fd", "/proc/self/fd"}, {"stdin", "/proc/self/fd/0"}, {"stdout", "/proc/self/fd/1"}, {"stderr", "/proc/self/fd/2"}} {
		if err := devRoot.Symlink(link.target, link.name); err != nil {
			return err
		}
	}
	return nil
}
