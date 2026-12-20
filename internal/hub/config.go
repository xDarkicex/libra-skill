package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

const defaultName = "default"

var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type config struct {
	Version int               `json:"version"`
	Hubs    map[string]string `json:"hubs"`
}

type Repository struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Default bool   `json:"default"`
}

func loadConfig(root string) (config, error) {
	c := config{Version: 1, Hubs: map[string]string{}}
	raw, err := os.ReadFile(filepath.Join(root, "hub.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, errs.Config("read hub configuration: %v", err)
	}
	return parseConfig(raw)
}

func parseConfig(raw []byte) (config, error) {
	var c config
	var legacy string
	if json.Unmarshal(raw, &legacy) == nil {
		c = config{Version: 1, Hubs: map[string]string{defaultName: legacy}}
	} else if err := json.Unmarshal(raw, &c); err != nil || c.Version != 1 || c.Hubs == nil {
		return c, errs.Config("invalid hub configuration")
	}
	for name, url := range c.Hubs {
		if !aliasPattern.MatchString(name) || !validURL(url) {
			return c, errs.Config("invalid hub configuration entry")
		}
	}
	return c, nil
}

func (c config) save(root string) error {
	return saveAtomic(filepath.Join(root, "hub.json"), c)
}

func saveAtomic(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hub-config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(value); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (c config) list() Result {
	repos := make([]Repository, 0, len(c.Hubs))
	for _, name := range sortedNames(c.Hubs) {
		repos = append(repos, Repository{Name: name, URL: c.Hubs[name], Default: name == defaultName})
	}
	return Result{Hubs: &repos}
}

func (c config) remove(root, name string) (Result, error) {
	if _, exists := c.Hubs[name]; !exists {
		return Result{}, errs.NotFound("unknown hub %q", name)
	}
	delete(c.Hubs, name)
	return c.list(), c.save(root)
}

func (c config) register(o Options, url string) (Result, error) {
	name := o.Arg
	if o.Action == "init" {
		name = defaultName
	}
	c.Hubs[name] = url
	return c.list(), c.save(o.Root)
}

func (c config) lookup(name string) (string, error) {
	if name == "" {
		name = defaultName
		if c.Hubs[name] == "" {
			return "", errs.Config("configure a default with hub init or select a named hub")
		}
	}
	url, ok := c.Hubs[name]
	if !ok {
		return "", errs.NotFound("unknown hub %q", name)
	}
	return url, nil
}

func (c config) destination(o Options) (string, error) {
	switch o.Action {
	case "init":
		return validateURL(o.Arg)
	case "add":
		return c.validateAddition(o)
	case "push", "push-tests", "track":
		if o.From != "" {
			return "", errs.Usage("use --to <name> for push")
		}
		return c.lookup(o.To)
	}
	if o.From != "" && !aliasPattern.MatchString(o.From) {
		return validateURL(o.From)
	}
	return c.lookup(o.From)
}

func Run(ctx context.Context, o Options) (Result, error) {
	c, err := loadConfig(o.Root)
	if err != nil {
		return Result{}, err
	}
	switch o.Action {
	case "list":
		if o.From == "" {
			return c.list(), nil
		}
	case "untrack", "unpin", "tracking":
		return localTracking(o)
	case "remove":
		return c.remove(o.Root, o.Arg)
	}
	return c.route(ctx, o)
}

func (c config) route(ctx context.Context, o Options) (Result, error) {
	if o.Action == "update" && o.All && o.From == "" {
		return c.updateAll(ctx, o)
	}
	if err := c.routePush(&o); err != nil {
		return Result{}, err
	}
	url, err := c.origin(o)
	if err != nil {
		return Result{}, err
	}
	return c.withCheckout(ctx, o, url)
}

func (repo Repository) line() string {
	return fmt.Sprintf("%s\t%s", repo.Name, repo.URL)
}

func (c config) validateAddition(o Options) (string, error) {
	if !aliasPattern.MatchString(o.Arg) || o.Arg == defaultName {
		return "", errs.Usage("use a hub name starting with a letter or digit, excluding default")
	}
	if _, ok := c.Hubs[o.Arg]; ok {
		return "", errs.Conflict("hub %q already exists", o.Arg)
	}
	return validateURL(o.URL)
}
