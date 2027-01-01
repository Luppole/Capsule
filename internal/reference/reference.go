// Package reference parses image names the way Docker users type them.
package reference

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	defaultRegistry = "docker.io"
	defaultTag      = "latest"
)

var (
	repositoryPattern = regexp.MustCompile(`^[a-z0-9]+(?:[._-]+[a-z0-9]+)*(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*$`)
	registryPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*(?::[0-9]+)?$`)
	tagPattern        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestPattern     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

// Reference is a fully qualified image name.
type Reference struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

// Parse expands a short name such as "alpine" to docker.io/library/alpine:latest.
func Parse(name string) (Reference, error) {
	if name == "" {
		return Reference{}, errors.New("image name is empty")
	}
	ref := Reference{Registry: defaultRegistry}

	rest, digest, hasDigest := strings.Cut(name, "@")
	if hasDigest {
		if !digestPattern.MatchString(digest) {
			return Reference{}, fmt.Errorf("invalid digest in image name %q", name)
		}
		ref.Digest = digest
	}

	// The first component is a registry only if it looks like a host name.
	// Otherwise "user/app" would be read as a host called "user".
	if first, remainder, ok := strings.Cut(rest, "/"); ok &&
		(strings.ContainsAny(first, ".:") || first == "localhost") {
		ref.Registry, rest = first, remainder
	}

	// Any registry port is gone by now, so a colon can only start a tag.
	repository, tag, hasTag := strings.Cut(rest, ":")
	switch {
	case hasTag:
		ref.Tag = tag
	case !hasDigest:
		ref.Tag = defaultTag
	}
	if ref.Registry == "index.docker.io" {
		ref.Registry = defaultRegistry
	}
	if ref.Registry == defaultRegistry && !strings.Contains(repository, "/") {
		repository = "library/" + repository
	}
	ref.Repository = repository

	if !registryPattern.MatchString(ref.Registry) || !repositoryPattern.MatchString(repository) ||
		(ref.Tag != "" && !tagPattern.MatchString(ref.Tag)) || (hasTag && tag == "") {
		return Reference{}, fmt.Errorf("invalid image name %q", name)
	}
	return ref, nil
}

// String returns the fully qualified name.
func (r Reference) String() string {
	return r.Registry + "/" + r.Repository + r.suffix()
}

// Familiar returns the short form that users type, such as "alpine:3.20".
func (r Reference) Familiar() string {
	name := r.Repository
	if r.Registry != defaultRegistry {
		return r.Registry + "/" + name + r.suffix()
	}
	return strings.TrimPrefix(name, "library/") + r.suffix()
}

// Identifier is the tag or digest to request from a registry.
func (r Reference) Identifier() string {
	if r.Digest != "" {
		return r.Digest
	}
	return r.Tag
}

func (r Reference) suffix() string {
	s := ""
	if r.Tag != "" {
		s = ":" + r.Tag
	}
	if r.Digest != "" {
		s += "@" + r.Digest
	}
	return s
}
