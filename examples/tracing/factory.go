/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package modelservingtrace implements the experimental inference trace processor.
package modelservingtrace

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/processor"
)

const (
	vllm   = "vllm"
	sglang = "sglang"
)

// Config selects the model servers in a shared Collector by exact service.name.
type Config struct {
	Services map[string]Service `mapstructure:"services"`
}

// Service describes one deployment. Model is the caller's alias, and is only
// suitable for an endpoint where all requests use that alias.
type Service struct {
	Engine string `mapstructure:"engine"`
	Role   string `mapstructure:"role"`
	Model  string `mapstructure:"model"`
}

func (c *Config) Validate() error {
	if len(c.Services) == 0 {
		return errors.New("at least one service is required")
	}
	for name, s := range c.Services {
		if name == "" || (s.Engine != vllm && s.Engine != sglang) {
			return fmt.Errorf("service %q requires a name and engine vllm or sglang", name)
		}
		switch s.Role {
		case "", "prefill", "decode", "unified":
		default:
			return fmt.Errorf("invalid role %q for service %q", s.Role, name)
		}
	}
	return nil
}

// NewFactory registers a traces-only processor with the Collector.
func NewFactory() processor.Factory {
	return processor.NewFactory(
		component.MustNewType("modelservingtrace"),
		func() component.Config { return &Config{} },
		processor.WithTraces(createTraces, component.StabilityLevelDevelopment),
	)
}

func createTraces(_ context.Context, _ processor.Settings, cfg component.Config, next consumer.Traces) (processor.Traces, error) {
	c := cfg.(*Config)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &traceProcessor{config: c, next: next}, nil
}
