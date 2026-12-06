package vfs

import (
	"bufio"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"sync"
)

// Chmod implements Chmoder.
func (s *SFTP) Chmod(p string, mode fs.FileMode) error {
	if err := s.client.Chmod(p, mode); err != nil {
		return fmt.Errorf("change permissions of %q: %w", p, err)
	}
	return nil
}

// Chown implements Chowner.
func (s *SFTP) Chown(p string, uid, gid int) error {
	if err := s.client.Chown(p, uid, gid); err != nil {
		return fmt.Errorf("change owner of %q: %w", p, err)
	}
	return nil
}

// idNames reads /etc/passwd or /etc/group of the server once, to turn names
// into ids and back. A server without these files simply shows numbers.
type idNames struct {
	once   sync.Once
	byName map[string]int
	byID   map[int]string
}

func (s *SFTP) load(n *idNames, file string) {
	n.once.Do(func() {
		n.byName, n.byID = map[string]int{}, map[int]string{}
		in, err := s.client.Open(file)
		if err != nil {
			return
		}
		defer in.Close()
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			// name:password:id:...
			parts := strings.Split(sc.Text(), ":")
			if len(parts) < 3 || strings.HasPrefix(parts[0], "#") {
				continue
			}
			id, err := strconv.Atoi(parts[2])
			if err != nil {
				continue
			}
			if _, dup := n.byName[parts[0]]; !dup {
				n.byName[parts[0]] = id
			}
			if _, dup := n.byID[id]; !dup {
				n.byID[id] = parts[0]
			}
		}
	})
}

func (s *SFTP) lookup(n *idNames, file, kind, name string) (int, error) {
	if id, err := strconv.Atoi(name); err == nil {
		return id, nil
	}
	s.load(n, file)
	if id, ok := n.byName[name]; ok {
		return id, nil
	}
	return 0, fmt.Errorf("unknown %s %q on the server", kind, name)
}

// LookupUser implements Chowner.
func (s *SFTP) LookupUser(name string) (int, error) {
	return s.lookup(&s.users, "/etc/passwd", "user", name)
}

// LookupGroup implements Chowner.
func (s *SFTP) LookupGroup(name string) (int, error) {
	return s.lookup(&s.groups, "/etc/group", "group", name)
}

// UserName implements Chowner.
func (s *SFTP) UserName(uid int) string {
	s.load(&s.users, "/etc/passwd")
	if n, ok := s.users.byID[uid]; ok {
		return n
	}
	return strconv.Itoa(uid)
}

// GroupName implements Chowner.
func (s *SFTP) GroupName(gid int) string {
	s.load(&s.groups, "/etc/group")
	if n, ok := s.groups.byID[gid]; ok {
		return n
	}
	return strconv.Itoa(gid)
}
