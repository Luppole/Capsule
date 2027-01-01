package build

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Luppole/Capsule/internal/engine"
	"github.com/Luppole/Capsule/internal/image"
	"github.com/Luppole/Capsule/internal/overlay"
	"github.com/Luppole/Capsule/internal/reference"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// scratch is the name of the empty base image.
const scratch = "scratch"

// Options describes a build.
type Options struct {
	Context    string
	Dockerfile string
	Names      []reference.Reference
	Args       map[string]string
	Network    string
	NoCache    bool
	Output     io.Writer
	// Pull downloads a base image that is not in the store.
	Pull func(ctx context.Context, name string) error
}

// result is a finished stage, or the state of one in progress.
type result struct {
	// key identifies everything that led to this point. Two builds that reach
	// the same key have the same files, which is what makes caching work.
	key    string
	layers []string
	config image.Config
	size   int64
	// args holds the ARG values that are visible here.
	args map[string]string
	// ownCmd is set once this stage has its own CMD.
	ownCmd bool
}

type builder struct {
	opts    Options
	engine  *engine.Engine
	file    *dockerfile
	context source
	global  map[string]string
	stages  map[int]*result
	salt    string
}

// Run builds an image and saves it under the names in opts.
func Run(ctx context.Context, e *engine.Engine, opts Options) (image.Image, error) {
	// The store must keep the new layers until the image refers to them.
	release, err := e.Images.Hold()
	if err != nil {
		return image.Image{}, err
	}
	defer release()

	f, err := os.Open(opts.Dockerfile)
	if err != nil {
		return image.Image{}, err
	}
	defer func() { _ = f.Close() }()
	file, err := parse(f)
	if err != nil {
		return image.Image{}, fmt.Errorf("%s: %w", filepath.Base(opts.Dockerfile), err)
	}
	ignore, err := readIgnore(opts.Context)
	if err != nil {
		return image.Image{}, err
	}
	b := &builder{
		opts: opts, engine: e, file: file, global: map[string]string{}, stages: map[int]*result{},
		context: source{root: opts.Context, ignore: ignore},
	}
	if opts.NoCache {
		b.salt = rand.Text()
	}
	for _, arg := range file.args {
		if err := b.declareArg(arg, b.global, b.global); err != nil {
			return image.Image{}, err
		}
	}

	// Building the last stage also builds the ones that it needs, and no others.
	final, err := b.stage(ctx, len(file.stages)-1)
	if err != nil {
		return image.Image{}, err
	}
	content, err := json.Marshal([]any{final.layers, final.config})
	if err != nil {
		return image.Image{}, err
	}
	img := image.Image{
		ID: fmt.Sprintf("%x", sha256.Sum256(content)), Created: time.Now(), Size: final.size,
		Layers: final.layers, Config: final.config,
	}
	return img, e.Images.Put(img, opts.Names...)
}

func (b *builder) stage(ctx context.Context, number int) (*result, error) {
	if done, ok := b.stages[number]; ok {
		return done, nil
	}
	s := b.file.stages[number]
	r, err := b.base(ctx, number)
	if err != nil {
		return nil, err
	}
	for i, step := range s.steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		label := s.name
		if label == "" {
			label = strconv.Itoa(number)
		}
		b.printf("[%s %d/%d] %s\n", label, i+1, len(s.steps), step.text)
		if err := b.step(ctx, number, r, step); err != nil {
			return nil, step.errorf("%w", err)
		}
	}
	b.stages[number] = r
	return r, nil
}

// base starts a stage from an image, from an earlier stage, or from nothing.
func (b *builder) base(ctx context.Context, number int) (*result, error) {
	from := b.file.stages[number].from
	expanded, err := words(from.rest, b.lookupGlobal)
	if err != nil || len(expanded) != 1 {
		return nil, from.errorf("cannot read the image name %q", from.rest)
	}
	name := expanded[0]
	if name == scratch {
		return &result{key: scratch + b.salt, args: map[string]string{}}, nil
	}
	if earlier, ok := b.findStage(name, number); ok {
		parent, err := b.stage(ctx, earlier)
		if err != nil {
			return nil, err
		}
		child := *parent
		child.layers, child.args, child.ownCmd = slices.Clone(parent.layers), map[string]string{}, false
		child.config = cloneConfig(parent.config)
		return &child, nil
	}
	img, err := b.image(ctx, name)
	if err != nil {
		return nil, from.errorf("%w", err)
	}
	return &result{key: img.ID + b.salt, layers: img.Layers, config: cloneConfig(img.Config), size: img.Size, args: map[string]string{}}, nil
}

// cloneConfig copies the parts that later steps change in place.
func cloneConfig(c image.Config) image.Config {
	c.Env, c.Labels, c.ExposedPorts = slices.Clone(c.Env), maps.Clone(c.Labels), maps.Clone(c.ExposedPorts)
	return c
}

func (b *builder) image(ctx context.Context, name string) (image.Image, error) {
	img, err := b.engine.Images.Get(name)
	if !errors.Is(err, image.ErrNotFound) {
		return img, err
	}
	if err := b.opts.Pull(ctx, name); err != nil {
		return image.Image{}, err
	}
	return b.engine.Images.Get(name)
}

// findStage finds an earlier stage by name or number.
func (b *builder) findStage(name string, before int) (int, bool) {
	for i := range before {
		if b.file.stages[i].name == strings.ToLower(name) && name != "" {
			return i, true
		}
	}
	return 0, false
}

func (b *builder) step(ctx context.Context, number int, r *result, step instruction) error {
	// RUN is left alone, because its shell replaces variables.
	var fields []string
	if step.name != "RUN" && step.name != "CMD" && step.name != "ENTRYPOINT" && step.name != "ARG" {
		var err error
		if fields, err = words(step.rest, r.lookup); err != nil {
			return err
		}
		if step.command != nil {
			fields = step.command
		}
		if len(fields) == 0 {
			return errors.New("a value is missing")
		}
	}

	switch step.name {
	case "RUN":
		return b.run(r, step)
	case "COPY", "ADD":
		return b.copy(ctx, number, r, step, fields)
	case "ARG":
		return b.declareArg(step, r.args, b.global)
	case "ENV":
		pairs, err := keyValues(step, fields)
		if err != nil {
			return err
		}
		for _, pair := range pairs {
			r.config.Env = setEnv(r.config.Env, pair[0], pair[1])
		}
	case "LABEL":
		pairs, err := keyValues(step, fields)
		if err != nil {
			return err
		}
		if r.config.Labels == nil {
			r.config.Labels = map[string]string{}
		}
		for _, pair := range pairs {
			r.config.Labels[pair[0]] = pair[1]
		}
	case "WORKDIR":
		r.config.WorkingDir = r.absolute(fields[0])
	case "USER":
		r.config.User = fields[0]
	case "CMD":
		r.config.Cmd, r.ownCmd = commandForm(step), true
	case "ENTRYPOINT":
		r.config.Entrypoint = commandForm(step)
		if !r.ownCmd {
			// The base image's CMD was meant for its own entry point.
			r.config.Cmd = nil
		}
	case "EXPOSE":
		if r.config.ExposedPorts == nil {
			r.config.ExposedPorts = map[string]struct{}{}
		}
		for _, port := range fields {
			if !strings.Contains(port, "/") {
				port += "/tcp"
			}
			r.config.ExposedPorts[port] = struct{}{}
		}
	case "STOPSIGNAL":
		if _, err := engine.ParseSignal(fields[0]); err != nil {
			return err
		}
		r.config.StopSignal = fields[0]
	case "VOLUME", "MAINTAINER":
		b.printf("  ignored, because Capsule does not use it\n")
	}
	return nil
}

func (b *builder) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(b.opts.Output, format, args...)
}

// run executes a command in a container, and keeps its changes as a layer.
func (b *builder) run(r *result, step instruction) error {
	env := slices.Clone(r.config.Env)
	for _, name := range slices.Sorted(maps.Keys(r.args)) {
		if _, set := getEnv(env, name); !set {
			env = append(env, name+"="+r.args[name])
		}
	}
	args := commandForm(step)
	inputs, err := json.Marshal([]any{args, env, r.config.WorkingDir, r.config.User})
	if err != nil {
		return err
	}
	return b.addLayer(r, "RUN", string(inputs), func(id string) error {
		code, err := b.engine.RunStep(engine.Step{
			Layers: r.layers, Args: args, Env: env, Cwd: r.config.WorkingDir, User: r.config.User,
			Network: b.opts.Network, Output: b.opts.Output,
		}, id)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("the command failed with exit code %d", code)
		}
		return nil
	})
}

func (b *builder) copy(ctx context.Context, number int, r *result, step instruction, fields []string) error {
	if len(fields) < 2 {
		return errors.New("it needs a source and a destination")
	}
	patterns, destination := fields[:len(fields)-1], r.absolute(fields[len(fields)-1])
	from, fromKey, cleanup, err := b.source(ctx, number, step)
	if err != nil {
		return err
	}
	defer cleanup()
	var names []string
	for _, pattern := range patterns {
		if step.name == "ADD" && (strings.Contains(pattern, "://") || isArchive(pattern)) {
			return errors.New("ADD can only copy plain files here. Use RUN to download or unpack")
		}
		matches, err := from.match(pattern)
		if err != nil {
			return err
		}
		names = append(names, matches...)
	}
	content := fromKey
	if content == "" {
		if content, err = from.digest(names); err != nil {
			return err
		}
	}
	inputs, err := json.Marshal([]any{names, destination, step.flags["chown"], content})
	if err != nil {
		return err
	}
	return b.addLayer(r, "COPY", string(inputs), func(id string) error {
		return b.changeFiles(r.layers, id, func(root string) error {
			as, err := findOwner(root, step.flags["chown"])
			if err != nil {
				return err
			}
			return from.copyInto(root, names, destination, as)
		})
	})
}

func isArchive(name string) bool {
	return slices.ContainsFunc([]string{".tar", ".tar.gz", ".tgz", ".tar.xz", ".tar.bz2"}, func(suffix string) bool {
		return strings.HasSuffix(name, suffix)
	})
}

// source returns the files that COPY reads. For another stage or image, it
// also returns a key that identifies them, so there is no need to read them all.
func (b *builder) source(ctx context.Context, number int, step instruction) (source, string, func(), error) {
	nothing := func() {}
	name, ok := step.flags["from"]
	if !ok {
		return b.context, "", nothing, nil
	}
	var key string
	var layers []string
	stageNumber, found := b.findStage(name, number)
	if n, err := strconv.Atoi(name); !found && err == nil && n >= 0 && n < number {
		stageNumber, found = n, true
	}
	if found {
		r, err := b.stage(ctx, stageNumber)
		if err != nil {
			return source{}, "", nothing, err
		}
		key, layers = r.key, r.layers
	} else {
		img, err := b.image(ctx, name)
		if err != nil {
			return source{}, "", nothing, err
		}
		key, layers = img.ID, img.Layers
	}
	mounted, cleanup, err := b.mount(layers)
	if err != nil {
		return source{}, "", nothing, err
	}
	return source{root: mounted.Target}, key, cleanup, nil
}

// addLayer advances the key and creates a layer, unless an earlier build has
// already made the same one.
func (b *builder) addLayer(r *result, kind, inputs string, create func(id string) error) error {
	key := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s", r.key, kind, inputs)))
	id := image.LayerID(key)
	if b.engine.Images.HasLayer(id) {
		b.printf("  cached\n")
	} else if err := create(id); err != nil {
		return err
	}
	size, err := diskUsage(filepath.Join(b.engine.Images.LayersDir(), id))
	if err != nil {
		return err
	}
	r.key, r.size = key, r.size+size
	r.layers = append(slices.Clone(r.layers), id)
	return nil
}

// changeFiles lets change edit the files directly, and keeps the result as a layer.
func (b *builder) changeFiles(layers []string, id string, change func(root string) error) error {
	mounted, cleanup, err := b.mount(layers)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := change(mounted.Target); err != nil {
		return err
	}
	if err := mounted.Unmount(); err != nil {
		return err
	}
	return b.engine.Images.AddLayer(mounted.Upper, id)
}

// mount makes layers visible in a temporary directory.
func (b *builder) mount(layers []string) (overlay.FS, func(), error) {
	dir, err := b.engine.Images.TempDir()
	if err != nil {
		return overlay.FS{}, nil, err
	}
	mounted := overlay.FS{
		LayersDir: b.engine.Images.LayersDir(), Layers: layers,
		Upper: filepath.Join(dir, "upper"), Work: filepath.Join(dir, "work"), Target: filepath.Join(dir, "rootfs"),
	}
	if err := mounted.Mount(); err != nil {
		_ = os.RemoveAll(dir)
		return overlay.FS{}, nil, err
	}
	return mounted, func() {
		// This fails without harm if the filesystem is already unmounted.
		_ = mounted.Unmount()
		_ = os.RemoveAll(dir)
	}, nil
}

func findOwner(root, spec string) (owner, error) {
	if spec == "" {
		return owner{}, nil
	}
	uid, gid, err := sandbox.LookupOwner(root, spec)
	return owner{uid, gid}, err
}

// declareArg gives an ARG its value: from the command line, then from its own
// default, and then from an ARG before the first FROM.
func (b *builder) declareArg(step instruction, args, global map[string]string) error {
	fields, err := words(step.rest, func(name string) (string, bool) { v, ok := args[name]; return v, ok })
	if err != nil {
		return err
	}
	for _, field := range fields {
		name, value, hasDefault := strings.Cut(field, "=")
		if given, ok := b.opts.Args[name]; ok {
			value = given
		} else if inherited, ok := global[name]; ok && !hasDefault {
			value = inherited
		} else if !hasDefault {
			continue
		}
		args[name] = value
	}
	return nil
}

func (b *builder) lookupGlobal(name string) (string, bool) { v, ok := b.global[name]; return v, ok }

// lookup finds a variable. ENV wins over ARG, like in Docker.
func (r *result) lookup(name string) (string, bool) {
	if value, ok := getEnv(r.config.Env, name); ok {
		return value, true
	}
	value, ok := r.args[name]
	return value, ok
}

// absolute resolves a path against the working directory, and keeps a trailing
// slash because COPY gives it a meaning.
func (r *result) absolute(name string) string {
	full := path.Join("/", name)
	if !path.IsAbs(name) {
		full = path.Join("/", r.config.WorkingDir, name)
	}
	if full != "/" && (strings.HasSuffix(name, "/") || name == "." || strings.HasSuffix(name, "/.")) {
		full += "/"
	}
	return full
}

// commandForm returns a command as a list. Text that is not a JSON list runs in a shell.
func commandForm(step instruction) []string {
	if step.command != nil {
		return step.command
	}
	return []string{"/bin/sh", "-c", step.rest}
}

// keyValues reads "a=b c=d", and the older form "a b".
func keyValues(step instruction, fields []string) ([][2]string, error) {
	if !strings.Contains(strings.Fields(step.rest)[0], "=") {
		if len(fields) < 2 {
			return nil, errors.New("use name=value")
		}
		return [][2]string{{fields[0], strings.Join(fields[1:], " ")}}, nil
	}
	var pairs [][2]string
	for _, field := range fields {
		name, value, ok := strings.Cut(field, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("%q is not in the form name=value", field)
		}
		pairs = append(pairs, [2]string{name, value})
	}
	return pairs, nil
}

func getEnv(env []string, name string) (string, bool) {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value, true
		}
	}
	return "", false
}

func setEnv(env []string, name, value string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(entry string) bool { return strings.HasPrefix(entry, name+"=") })
	return append(env, name+"="+value)
}

func diskUsage(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}
