//go:build linux

package uevent

import (
	"errors"
	"strings"
)

// ErrMalformed means a datagram does not contain a complete kernel event record.
var ErrMalformed = errors.New("uevent: malformed event")

// Action is the event action reported by Linux. Unrecognized values are preserved.
type Action string

// Add reports a device addition.
const Add Action = "add"

// Remove reports a device removal.
const Remove Action = "remove"

// Change reports a device change.
const Change Action = "change"

// Event describes one device notification. Each event owns its properties.
type Event struct {
	// Properties contains the recorded properties, including the core fields and
	// unknown keys. For repeated keys the last value wins.
	Properties map[string]string
	// Action identifies the device operation.
	Action Action
	// DevPath is the kernel's device path relative to the sysfs root, with a leading slash.
	DevPath string
	// Subsystem is the kernel subsystem name, such as "block" or "net".
	Subsystem string
}

// ParseEvent decodes a captured NUL-delimited kernel event. ACTION and DEVPATH
// must agree with the action@path header, and SUBSYSTEM must be nonempty.
// Malformed input returns a zero Event and ErrMalformed. The result owns its
// data. Sender validation belongs to [Listener.ReadEvent].
func ParseEvent(data []byte) (Event, error) {
	record, terminated := strings.CutSuffix(string(data), "\x00")
	header, fields, hasProperties := strings.Cut(record, "\x00")
	action, path, hasPath := strings.Cut(header, "@")
	validHeader := hasPath && action != "" && strings.HasPrefix(path, "/")
	if !terminated || !hasProperties || !validHeader {
		return Event{}, ErrMalformed
	}

	properties, err := parseProperties(fields, action, path)
	if err != nil {
		return Event{}, err
	}

	subsystem := properties["SUBSYSTEM"]
	if properties["ACTION"] == "" || properties["DEVPATH"] == "" || subsystem == "" {
		return Event{}, ErrMalformed
	}
	return Event{Action: Action(action), DevPath: path, Subsystem: subsystem, Properties: properties}, nil
}

func parseProperties(fields, action, path string) (map[string]string, error) {
	properties := make(map[string]string)
	for field := range strings.SplitSeq(fields, "\x00") {
		key, value, hasValue := strings.Cut(field, "=")
		if !hasValue || key == "" {
			return nil, ErrMalformed
		}
		conflictingAction := key == "ACTION" && value != action
		conflictingPath := key == "DEVPATH" && value != path
		if conflictingAction || conflictingPath {
			return nil, ErrMalformed
		}
		properties[key] = value
	}
	return properties, nil
}
