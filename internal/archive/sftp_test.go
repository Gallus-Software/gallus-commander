package archive

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"guisan/internal/sftptest"
	"guisan/internal/vfs"
)

// TestArchivesOnSFTP packs onto a remote file system and unpacks from it, for
// all formats. The in-process SFTP server serves POSIX paths, so Linux only.
func TestArchivesOnSFTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process SFTP server needs Linux")
	}
	srv := sftptest.Start(t)
	remote, err := vfs.DialSFTP(context.Background(), vfs.SFTPConfig{
		Host: srv.Host, Port: srv.Port, User: sftptest.User, Password: sftptest.Password,
		KnownHosts: filepath.Join(t.TempDir(), "known_hosts"), Confirm: func(vfs.HostKeyInfo) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	local := vfs.NewLocal()

	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			src := sampleTree(t)
			remoteDir := t.TempDir()
			arch := filepath.Join(remoteDir, "x"+format.Ext())
			if _, err := Pack(context.Background(), local, src, []string{"a.txt", "sub"}, remote, arch, format, vfs.Options{}); err != nil {
				t.Fatalf("Pack to SFTP: %v", err)
			}
			dst := t.TempDir()
			if _, err := Unpack(context.Background(), remote, arch, local, dst, vfs.Options{}); err != nil {
				t.Fatalf("Unpack from SFTP: %v", err)
			}
			if got := read(t, filepath.Join(dst, "sub", "b.txt")); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
			// And back: unpack onto the remote side.
			rdst := t.TempDir()
			if _, err := Unpack(context.Background(), local, arch, remote, rdst, vfs.Options{}); err != nil {
				t.Fatalf("Unpack to SFTP: %v", err)
			}
			if got := read(t, filepath.Join(rdst, "a.txt")); got != "alpha" {
				t.Errorf("a.txt = %q", got)
			}
		})
	}
}

// TestMountAndChangeAnArchiveOnSFTP opens an archive that lies on a remote
// file system, adds a file and rewrites it there.
func TestMountAndChangeAnArchiveOnSFTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process SFTP server needs Linux")
	}
	srv := sftptest.Start(t)
	remote, err := vfs.DialSFTP(context.Background(), vfs.SFTPConfig{
		Host: srv.Host, Port: srv.Port, User: sftptest.User, Password: sftptest.Password,
		KnownHosts: filepath.Join(t.TempDir(), "known_hosts"), Confirm: func(vfs.HostKeyInfo) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	local := vfs.NewLocal()

	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			arch := filepath.Join(t.TempDir(), "r"+format.Ext())
			if _, err := Pack(context.Background(), local, sampleTree(t), []string{"a.txt", "sub"}, remote, arch, format, vfs.Options{}); err != nil {
				t.Fatal(err)
			}
			a, err := Mount(context.Background(), remote, arch, vfs.Options{})
			if err != nil {
				t.Fatalf("Mount: %v", err)
			}
			defer a.Close()
			extra := filepath.Join(t.TempDir(), "n.txt")
			write(t, extra, "n")
			if _, err := vfs.Copy(context.Background(), local, a, []vfs.Item{{Src: extra, Dst: "/n.txt"}}, vfs.Options{}); err != nil {
				t.Fatal(err)
			}
			if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			b, err := Mount(context.Background(), remote, arch, vfs.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if got := readAll(t, b, "/n.txt"); got != "n" {
				t.Errorf("n.txt = %q", got)
			}
			if got := readAll(t, b, "/sub/b.txt"); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
		})
	}
}
