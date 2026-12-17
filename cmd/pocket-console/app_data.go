package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"pocket-console/internal/appadmin"
)

func parseDataOwner(uid, gid string) (int, int, error) {
	if uid == "" {
		uid = "1000"
	}
	if gid == "" {
		gid = "1000"
	}
	u, e := strconv.Atoi(uid)
	if e != nil || u < 0 || u > 2147483647 {
		return 0, 0, errors.New("Enter a numeric data owner UID")
	}
	g, e := strconv.Atoi(gid)
	if e != nil || g < 0 || g > 2147483647 {
		return 0, 0, errors.New("Enter a numeric data owner GID")
	}
	return u, g, nil
}
func (m *consoleAdministration) appDataDirectoryReady() bool {
	if !filepath.IsAbs(m.appDataDir) {
		return false
	}
	st, e := os.Lstat(m.appDataDir)
	return e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 && st.Mode().Perm()&0077 == 0
}
func (m *consoleAdministration) initializeAppData(spec appadmin.CustomApp) error {
	if e := appadmin.ValidateCustom(spec); e != nil {
		return e
	}
	if m.prepareData != nil {
		return m.prepareData(spec)
	}
	if !m.appDataDirectoryReady() {
		return errors.New("The private custom-app data mount is unavailable")
	}
	path := filepath.Join(m.appDataDir, spec.ID)
	if e := os.Mkdir(path, 0750); e != nil && !os.IsExist(e) {
		return errors.New("Could not initialize the app data directory")
	}
	st, e := os.Lstat(path)
	if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("The app data directory is unsafe")
	}
	// Never recurse or follow a caller-controlled link. Existing files retain
	// their contents and owners; only this dedicated directory is initialized.
	if e = os.Chown(path, spec.OwnerUID, spec.OwnerGID); e != nil {
		return errors.New("Could not assign data ownership; check the managed mount and CHOWN capability")
	}
	return nil
}
