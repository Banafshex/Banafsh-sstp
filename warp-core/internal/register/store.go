package register

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DeviceFileName is the record inside the data directory.
const DeviceFileName = "device.json"

const (
	recordPerm = 0o600
	dirPerm    = 0o700
)

// SaveDevice writes the device next to the identity with 0600 permissions.
func SaveDevice(dir string, d *Device) error {
	if d == nil {
		return errors.New("register: device is required")
	}
	if d.ID == "" || d.Token == "" {
		return errors.New("register: refusing to store a device without id or token")
	}

	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("register: %w", err)
	}
	return writeFile0600(dir, DeviceFileName, append(data, '\n'))
}

// LoadDevice reads the stored device.
func LoadDevice(dir string) (*Device, error) {
	path := filepath.Join(dir, DeviceFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("register: %w", err)
	}
	var d Device
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("register: %s: %w", path, err)
	}
	if d.ID == "" || d.Token == "" {
		return nil, fmt.Errorf("register: %s carries no id or token", path)
	}
	return &d, nil
}

// DeviceExists reports whether a device record is present.
func DeviceExists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, DeviceFileName))
	return err == nil
}

// RemoveDevice deletes the stored device.
func RemoveDevice(dir string) error {
	err := os.Remove(filepath.Join(dir, DeviceFileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("register: %w", err)
	}
	return nil
}

// writeFile0600 writes atomically: a crash must not leave a half-written
// identity behind, because that would register a new device on the next start.
func writeFile0600(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("register: %w", err)
	}

	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	_ = os.Remove(tmp)

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, recordPerm)
	if err != nil {
		return fmt.Errorf("register: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("register: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("register: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("register: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("register: %w", err)
	}
	return nil
}
