package templates

import (
	"context"
	"errors"
	"reflect"

	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/policy"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/configuration"
)

var templateCollections = map[string]string{
	"plan_templates":              "marketing",
	"qianchuan_product_templates": "qianchuan",
	"qianchuan_live_templates":    "qianchuan",
}

// WithPolicy exposes only permitted templates and merges writes into the full
// captured configuration. A filtered read must never delete hidden templates.
func WithPolicy(store ConfigStore, instance *policy.Instance) ConfigStore {
	if instance == nil || store == nil {
		return store
	}
	if scoped, ok := store.(scopedStore); ok && scoped.instance == instance {
		return store
	}
	return scopedStore{store: store, instance: instance}
}

type scopedStore struct {
	store    ConfigStore
	instance *policy.Instance
}

func templateAllowed(instance *policy.Instance, channel string, raw any) bool {
	if instance == nil || len(instance.Snapshot().AllowedSubjects[channel]) == 0 {
		return true
	}
	row := configuration.Object(raw)
	id, _ := configuration.Object(row["bindings"])["advertiser_id"].(string)
	return instance.CheckSubject(channel, "advertiser", id) == nil
}

func scopedConfig(config map[string]any, instance *policy.Instance) map[string]any {
	if instance == nil {
		return config
	}
	visible := configuration.CloneMap(config)
	for key, channel := range templateCollections {
		rows, ok := visible[key].(map[string]any)
		if !ok {
			continue
		}
		for id, row := range rows {
			if !templateAllowed(instance, channel, row) {
				delete(rows, id)
			}
		}
	}
	return visible
}

func (s scopedStore) Read(ctx context.Context) (map[string]any, error) {
	config, err := s.store.Read(ctx)
	if err != nil {
		return nil, err
	}
	return scopedConfig(config, s.instance), nil
}

func (s scopedStore) ReadWithRevision(ctx context.Context) (map[string]any, string, error) {
	config, revision, err := s.store.ReadWithRevision(ctx)
	if err != nil {
		return nil, "", err
	}
	return scopedConfig(config, s.instance), revision, nil
}

func (s scopedStore) CompareAndSwap(ctx context.Context, revision string, updated map[string]any) error {
	original, current, err := s.store.ReadWithRevision(ctx)
	if err != nil {
		return err
	}
	if current != revision {
		return errors.New("template configuration changed; read it again before writing")
	}
	merged := configuration.CloneMap(updated)
	for key, channel := range templateCollections {
		before := configuration.Object(original[key])
		after := configuration.Object(merged[key])
		for id, row := range after {
			if old, exists := before[id]; exists && !templateAllowed(s.instance, channel, old) {
				return policy.ErrDenied
			}
			if !reflect.DeepEqual(before[id], row) && !templateAllowed(s.instance, channel, row) {
				return policy.ErrDenied
			}
		}
		for id, row := range before {
			if !templateAllowed(s.instance, channel, row) {
				after[id] = row
				merged[key] = after
			}
		}
	}
	return s.store.CompareAndSwap(ctx, revision, merged)
}
