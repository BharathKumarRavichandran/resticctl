// Package target defines identities shared by execution, status, and scheduling.
package target

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

type Kind string

const (
	Profile Kind = "profile"
	Group   Kind = "group"
	Copy    Kind = "copy"
)

type Target struct {
	Kind    Kind
	Name    string
	Profile string
}

func ForProfile(name string) Target       { return Target{Kind: Profile, Name: name} }
func ForGroup(name string) Target         { return Target{Kind: Group, Name: name} }
func ForCopy(profile, name string) Target { return Target{Kind: Copy, Profile: profile, Name: name} }

func (t Target) Validate() error {
	if !ValidName(t.Name) {
		return fmt.Errorf("invalid profile name: %s", t.Name)
	}
	switch t.Kind {
	case Profile, Group:
		if t.Profile != "" {
			return fmt.Errorf("%s target must not have an owning profile", t.Kind)
		}
	case Copy:
		if !ValidName(t.Profile) {
			return fmt.Errorf("invalid profile name: %s", t.Profile)
		}
	default:
		return fmt.Errorf("unsupported target type %q", t.Kind)
	}
	return nil
}

// Key preserves the identity encoding used by existing state and scheduler jobs.
func (t Target) Key() string {
	switch t.Kind {
	case Group:
		return "group+" + t.Name
	case Copy:
		return t.Profile + "+copy+" + t.Name
	default:
		return t.Name
	}
}

func ParseKey(key string) (Target, error) {
	t := ForProfile(key)
	if name, ok := strings.CutPrefix(key, "group+"); ok {
		t = ForGroup(name)
	} else if profile, name, ok := strings.Cut(key, "+copy+"); ok {
		t = ForCopy(profile, name)
	}
	if err := t.Validate(); err != nil {
		return Target{}, err
	}
	return t, nil
}

func (t Target) Directory() string {
	switch t.Kind {
	case Group:
		return filepath.Join("groups", t.Name)
	case Copy:
		return filepath.Join("profiles", t.Profile, "copies", t.Name)
	default:
		return filepath.Join("profiles", t.Name)
	}
}

const MaxNameLength = 128

var portableName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func ValidName(name string) bool {
	if len(name) == 0 || len(name) > MaxNameLength || !portableName.MatchString(name) || strings.HasSuffix(name, ".") {
		return false
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" {
		return false
	}
	return !(len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9')
}
