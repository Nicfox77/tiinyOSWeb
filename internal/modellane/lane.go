// Package modellane shares kernel file locks with the private inference gateway.
package modellane

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Lane struct{ Dir string }
type Record struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Model  string `json:"model_id"`
}

func New(dir string) (*Lane, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("a shared absolute model-control directory is required")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("shared model-control directory is unsafe")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "installation.json"))
	var manifest struct {
		Protocol int  `json:"protocol"`
		Gateway  bool `json:"gateway_shared"`
		Host     bool `json:"host_forwarded"`
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.Protocol != 1 || !manifest.Gateway || !manifest.Host {
		return nil, errors.New("managed controller coordination has not been installed and verified")
	}
	return &Lane{Dir: dir}, nil
}
func (l *Lane) Acquire(ctx context.Context, owner string) (func(), error) {
	if _, e := os.Lstat(filepath.Join(l.Dir, "maintenance.json")); !os.IsNotExist(e) {
		return nil, errors.New("native maintenance is active or needs recovery")
	}
	file, err := os.OpenFile(filepath.Join(l.Dir, "device.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	release := func() { syscall.Flock(int(file.Fd()), syscall.LOCK_UN); file.Close() }
	if _, e := os.Lstat(filepath.Join(l.Dir, "maintenance.json")); !os.IsNotExist(e) {
		release()
		return nil, errors.New("native maintenance is active or needs recovery")
	}
	for _, name := range []string{"control.json", "interrupt.json"} {
		if raw, e := os.ReadFile(filepath.Join(l.Dir, name)); e == nil {
			var record Record
			if json.Unmarshal(raw, &record) != nil || owner == "" || record.ID != owner {
				release()
				return nil, errors.New("an unresolved model operation owns the device lane")
			}
		} else if !os.IsNotExist(e) {
			release()
			return nil, e
		}
	}
	file.Truncate(0)
	file.Seek(0, 0)
	_ = json.NewEncoder(file).Encode(map[string]any{"owner": "pocket-console", "operation": owner})
	return release, nil
}
func (l *Lane) Save(record Record) error { return Save(filepath.Join(l.Dir, "control.json"), record) }
func (l *Lane) Clear(id string) error    { return l.clear("control.json", id) }
func (l *Lane) SaveInterrupt(record Record) error {
	return Save(filepath.Join(l.Dir, "interrupt.json"), record)
}
func (l *Lane) ClearInterrupt(id string) error { return l.clear("interrupt.json", id) }
func (l *Lane) clear(name, id string) error {
	raw, e := os.ReadFile(filepath.Join(l.Dir, name))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var r Record
	if json.Unmarshal(raw, &r) != nil || r.ID != id {
		return errors.New("model intent identity changed")
	}
	return os.Remove(filepath.Join(l.Dir, name))
}
func Save(path string, value any) error {
	data, e := json.Marshal(value)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".intent-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

// Inference reports only a lock record that is currently held, never a stale
// record left behind by a terminated gateway process.
func (l *Lane) Inference() map[string]any {
	f, e := os.OpenFile(filepath.Join(l.Dir, "device.lock"), os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return nil
	}
	var data map[string]any
	if json.NewDecoder(f).Decode(&data) != nil {
		return nil
	}
	if data["owner"] != "inference-gateway" {
		return nil
	}
	return data
}
