package stacks

import (
	"context"
	"strings"

	"metronome/internal/modules"
)

type ResourceInput struct {
	HostID string
	Name   string
	ID     string
	Driver string
	Image  string
	Action string
}

type ContainerLogsInput struct {
	HostID string
	ID     string
	Tail   int
}

func (o *Ops) ContainerLogs(in ContainerLogsInput) (string, error) {
	return modules.StackContainerLogs(o.ctx(), in.HostID, in.ID, in.Tail)
}

func (o *Ops) StreamContainerLogs(ctx context.Context, in ContainerLogsInput, ready func(), emit func(string) error) error {
	return modules.StackContainerLogStream(ctx, o.ctx(), in.HostID, in.ID, in.Tail, ready, emit)
}

func (o *Ops) CreateNetwork(in ResourceInput) error {
	if err := modules.CreateStackNetwork(o.ctx(), in.HostID, in.Name, in.Driver); err != nil {
		return err
	}
	_ = o.Store.Audit("container.network.create", in.Name, in.HostID, "system")
	return nil
}

func (o *Ops) DeleteNetwork(in ResourceInput) error {
	id := in.ID
	if id == "" {
		id = in.Name
	}
	if err := modules.DeleteStackNetwork(o.ctx(), in.HostID, id); err != nil {
		return err
	}
	_ = o.Store.Audit("container.network.delete", id, in.HostID, "system")
	return nil
}

func (o *Ops) CreateVolume(in ResourceInput) error {
	if err := modules.CreateStackVolume(o.ctx(), in.HostID, in.Name); err != nil {
		return err
	}
	_ = o.Store.Audit("container.volume.create", in.Name, in.HostID, "system")
	return nil
}

func (o *Ops) DeleteVolume(in ResourceInput) error {
	name := in.Name
	if name == "" {
		name = in.ID
	}
	if err := modules.DeleteStackVolume(o.ctx(), in.HostID, name); err != nil {
		return err
	}
	_ = o.Store.Audit("container.volume.delete", name, in.HostID, "system")
	return nil
}

func (o *Ops) DeleteImage(in ResourceInput) error {
	ref := in.Image
	if ref == "" {
		ref = in.Name
	}
	if ref == "" {
		ref = in.ID
	}
	if err := modules.DeleteStackImage(o.ctx(), in.HostID, ref); err != nil {
		return err
	}
	_ = o.Store.Audit("container.image.delete", ref, in.HostID, "system")
	return nil
}

func (o *Ops) PruneImages(in ResourceInput) (modules.StackImagePruneResult, error) {
	result, err := modules.PruneStackImages(o.ctx(), in.HostID)
	if err != nil {
		return modules.StackImagePruneResult{}, err
	}
	_ = o.Store.Audit("container.image.prune", in.HostID, in.HostID, "system")
	return result, nil
}

func (o *Ops) ContainerAction(in ResourceInput) error {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if err := modules.ApplyStackContainer(o.ctx(), in.HostID, in.ID, action); err != nil {
		return err
	}
	label := in.Name
	if label == "" {
		label = in.ID
	}
	_ = o.Store.Audit("container."+action, label, in.HostID, "system")
	return nil
}
