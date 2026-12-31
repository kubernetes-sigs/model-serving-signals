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

package profile

import (
	"errors"
	"fmt"
	"os"

	"sigs.k8s.io/yaml"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

// Profile maps the contract signals onto the engine's native metrics.
// A contract signal that is absent from Signals is one the engine does not provide.
type Profile struct {
	// Name identifies the engine, e.g. "vllm".
	Name string `json:"name"`
	// Signals maps contract signals to PromQL instant-vector selectors.
	// Gauge signals may also map to a sum of selectors whose series carry the same labels.
	// Histogram signals select native histogram families to preserve their buckets.
	Signals map[string]string `json:"signals"`
}

// PromQL returns the PromQL mapping for a contract signal, and whether the engine provides it.
func (p *Profile) PromQL(signal *contract.Signal) (string, bool) {
	promQL, ok := p.Signals[signal.Name]
	return promQL, ok
}

// New creates a new Profile from the yaml file in the given filepath.
func New(filepath string) (*Profile, error) {
	bytes, err := os.ReadFile(filepath)
	if err != nil {
		return nil, fmt.Errorf("failed to read profile from path '%s': %w", filepath, err)
	}
	profile := &Profile{}
	if err := yaml.UnmarshalStrict(bytes, profile); err != nil {
		return nil, fmt.Errorf("invalid profile yaml '%s': %w", filepath, err)
	}
	if err := validate(profile); err != nil {
		return nil, fmt.Errorf("invalid profile: %w", err)
	}

	return profile, nil
}

// validate checks that the profile is well formed and maps only contract signals.
func validate(profile *Profile) error {
	var errs []error
	if profile.Name == "" {
		errs = append(errs, errors.New("name is required"))
	}
	if len(profile.Signals) == 0 {
		errs = append(errs, errors.New("signals map must contain at least one signal"))
	}
	for signal, promQL := range profile.Signals {
		if !contract.IsSignal(signal) {
			errs = append(errs, fmt.Errorf("'%s' is not a contract signal", signal))
		}
		if promQL == "" {
			errs = append(errs, fmt.Errorf("the value for signal '%s' is empty", signal))
		}
	}
	return errors.Join(errs...)
}
