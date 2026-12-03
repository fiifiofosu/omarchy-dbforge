package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/fiifiofosu/dbforge/internal/daemon"
	"github.com/fiifiofosu/dbforge/internal/engines"
	"github.com/fiifiofosu/dbforge/internal/model"
	"github.com/fiifiofosu/dbforge/internal/runtime"
)

type presetService struct {
	Engine string  `toml:"engine"`
	Idle   *string `toml:"idle_sleep"`
}

type presetInstance struct {
	id, ref, engine, version string
	idleAfter                *time.Duration
}

func readPreset(path string) (string, []presetInstance, error) {
	var file struct {
		Project   string                   `toml:"project"`
		Databases map[string]presetService `toml:"databases"`
	}
	md, err := toml.DecodeFile(path, &file)
	if err != nil {
		return "", nil, err
	}
	if keys := md.Undecoded(); len(keys) != 0 {
		return "", nil, fmt.Errorf("unknown key %s", keys[0])
	}
	if len(file.Databases) == 0 {
		return "", nil, fmt.Errorf("declare at least one database under [databases]")
	}

	names := make([]string, 0, len(file.Databases))
	for name := range file.Databases {
		names = append(names, name)
	}
	sort.Strings(names)
	instances := make([]presetInstance, 0, len(names))
	for _, name := range names {
		service := file.Databases[name]
		id := file.Project + "-" + name
		if err := daemon.ValidateProjectID(file.Project, id); err != nil {
			return "", nil, err
		}
		engine, version, err := engines.ParseRef(service.Engine)
		if err != nil {
			return "", nil, fmt.Errorf("database %s: %w", name, err)
		}
		inst := presetInstance{id: id, ref: engine.Name + ":" + version, engine: engine.Name, version: version}
		if service.Idle != nil {
			d, err := parseIdleAfter(*service.Idle)
			if err != nil {
				return "", nil, fmt.Errorf("database %s: %w", name, err)
			}
			inst.idleAfter = &d
		}
		instances = append(instances, inst)
	}
	return file.Project, instances, nil
}

func cmdProject(ctx context.Context, c *Client, command string, args []string) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	path := fs.String("file", "dbforge.toml", "path to the project preset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: dbctl %s [--file PATH]", command)
	}
	project, preset, err := readPreset(*path)
	if err != nil {
		return fmt.Errorf("%s: %w", *path, err)
	}
	instances, err := c.List(ctx)
	if err != nil {
		return err
	}
	existing := make(map[string]model.Instance, len(instances))
	for _, inst := range instances {
		existing[inst.ID] = inst
	}

	if command == "project-status" {
		return printProjectStatus(project, preset, existing)
	}

	// Validate every existing instance before creating, starting or stopping
	// any of them. The daemon repeats the checks for mutations.
	for _, service := range preset {
		inst, ok := existing[service.id]
		if !ok {
			continue
		}
		if inst.Project != project {
			return fmt.Errorf("%s is already in use by an instance outside project %s", inst.ID, project)
		}
		if command == "up" {
			if inst.Engine != service.engine || inst.Version != service.version {
				return fmt.Errorf("%s already uses %s:%s, preset requests %s", inst.ID, inst.Engine, inst.Version, service.ref)
			}
			if inst.Status == model.StatusMissing {
				return fmt.Errorf("%s has a missing container; resolve it before running up", inst.ID)
			}
		}
	}

	for _, service := range preset {
		if _, exists := existing[service.id]; exists {
			err = c.SetProjectState(ctx, service.id, daemon.ProjectAction{
				Project: project, Engine: service.engine, Version: service.version,
				Start: command == "up", IdleAfter: service.idleAfter,
			})
		} else if command == "up" {
			opt := daemon.CreateOptions{Project: project, Ref: service.ref, ID: service.id, Start: true}
			if service.idleAfter != nil {
				opt.IdleAfter = *service.idleAfter
			}
			_, err = c.CreateStream(ctx, opt, func(event runtime.PullEvent) {
				fmt.Fprintf(os.Stderr, "%s: %s\n", service.id, event.Message)
			})
		} else {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", service.id, err)
		}
		if command == "up" {
			fmt.Printf("%s running\n", service.id)
		} else {
			fmt.Printf("%s stopped\n", service.id)
		}
	}
	return nil
}

func printProjectStatus(project string, preset []presetInstance, existing map[string]model.Instance) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "INSTANCE\tENGINE\tPORT\tSTATUS\tIDLE SLEEP")
	for _, service := range preset {
		inst, ok := existing[service.id]
		switch {
		case !ok:
			fmt.Fprintf(tw, "%s\t%s\t-\tnot created\t-\n", service.id, service.ref)
		case inst.Project != project:
			fmt.Fprintf(tw, "%s\t%s\t-\tname in use\t-\n", service.id, service.ref)
		default:
			state := statusLabel(inst)
			if inst.Engine != service.engine || inst.Version != service.version {
				state += " (preset requests " + service.ref + ")"
			}
			fmt.Fprintf(tw, "%s\t%s:%s\t%d\t%s\t%s\n",
				inst.ID, inst.Engine, inst.Version, inst.Port, state, idleLabel(inst))
		}
	}
	return tw.Flush()
}

func parseIdleAfter(value string) (time.Duration, error) {
	if value == "off" {
		return 0, nil
	}
	after, err := time.ParseDuration(value)
	if err != nil || after == 0 {
		return 0, fmt.Errorf("idle sleep requires a duration such as 30m, or off")
	}
	return after, daemon.ValidateIdleAfter(after)
}

func idleLabel(inst model.Instance) string {
	if inst.IdleAfter == 0 {
		return "off"
	}
	if inst.IdleDeadline != nil {
		return fmt.Sprintf("%s (eligible at %s)", inst.IdleAfter, inst.IdleDeadline.Local().Format("15:04:05"))
	}
	return inst.IdleAfter.String()
}

func cmdIdleSleep(ctx context.Context, c *Client, args []string) error {
	if len(args) == 1 {
		instances, err := c.List(ctx)
		if err != nil {
			return err
		}
		for _, inst := range instances {
			if inst.ID == args[0] {
				fmt.Printf("%s: %s, idle sleep %s\n", inst.ID, statusLabel(inst), idleLabel(inst))
				return nil
			}
		}
		return fmt.Errorf("instance %s not found", args[0])
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: dbctl idle-sleep <id> [duration|off]")
	}
	after, err := parseIdleAfter(args[1])
	if err != nil {
		return err
	}
	if err := c.SetIdleAfter(ctx, args[0], after); err != nil {
		return err
	}
	state := "off"
	if after > 0 {
		state = after.String()
	}
	fmt.Printf("%s idle sleep: %s\n", args[0], state)
	return nil
}
