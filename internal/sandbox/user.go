package sandbox

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Luppole/Capsule/internal/rootpath"
)

type identity struct {
	uid, gid int
	groups   []int
	home     string
}

// lookupUser finds a "user[:group]" in the container's own user database.
// Both parts can be names or numbers, and an empty value means root.
func lookupUser(spec, passwdPath, groupPath string) (identity, error) {
	userName, groupName, hasGroup := strings.Cut(spec, ":")
	if userName == "" {
		userName = "0"
	}
	id := identity{uid: -1, home: "/"}
	loginName := ""
	err := eachRecord(passwdPath, 7, func(f []string) bool {
		uid, uidErr := strconv.Atoi(f[2])
		gid, gidErr := strconv.Atoi(f[3])
		if uidErr != nil || gidErr != nil || (f[0] != userName && f[2] != userName) {
			return false
		}
		id = identity{uid: uid, gid: gid, home: f[5]}
		loginName = f[0]
		return true
	})
	if err != nil {
		return identity{}, err
	}
	if id.uid < 0 {
		// Numbers work even when the image does not list them.
		uid, err := parseID(userName)
		if err != nil {
			return identity{}, fmt.Errorf("the image has no user named %q", userName)
		}
		id.uid = uid
	}

	if hasGroup {
		gid, err := lookupGroup(groupName, groupPath)
		if err != nil {
			return identity{}, err
		}
		id.gid = gid
		return id, nil
	}
	err = eachRecord(groupPath, 4, func(f []string) bool {
		if gid, err := strconv.Atoi(f[2]); err == nil && loginName != "" && slices.Contains(strings.Split(f[3], ","), loginName) {
			id.groups = append(id.groups, gid)
		}
		return false
	})
	return id, err
}

// LookupOwner finds a "user[:group]" in the user database of an image whose
// files are at root.
func LookupOwner(root, spec string) (uid, gid int, err error) {
	passwd, err := rootpath.Resolve(root, "/etc/passwd")
	if err != nil {
		return 0, 0, err
	}
	group, err := rootpath.Resolve(root, "/etc/group")
	if err != nil {
		return 0, 0, err
	}
	id, err := lookupUser(spec, passwd, group)
	return id.uid, id.gid, err
}

func lookupGroup(name, groupPath string) (int, error) {
	gid := -1
	err := eachRecord(groupPath, 4, func(f []string) bool {
		if f[0] != name {
			return false
		}
		n, err := strconv.Atoi(f[2])
		if err == nil {
			gid = n
		}
		return err == nil
	})
	if err != nil || gid >= 0 {
		return gid, err
	}
	if gid, err = parseID(name); err != nil {
		return 0, fmt.Errorf("the image has no group named %q", name)
	}
	return gid, nil
}

func parseID(s string) (int, error) {
	// The kernel reads the largest 32-bit value as "do not change".
	n, err := strconv.ParseUint(s, 10, 31)
	return int(n), err
}

// eachRecord calls fn for each line with enough colon-separated fields, until
// fn returns true. A missing file has no records.
func eachRecord(path string, fields int, fn func([]string) bool) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for scanner.Scan() {
		if record := strings.Split(scanner.Text(), ":"); len(record) >= fields && fn(record) {
			return nil
		}
	}
	return scanner.Err()
}
