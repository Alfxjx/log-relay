package fetch

import (
	"errors"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

type AgentAliases struct {
	Default string            `yaml:"default"`
	Agents  map[string]string `yaml:"agents"`
}

// ResolveAgent resolves an agent alias (or default) from a local YAML file, returning the raw input if not mapped.
func ResolveAgent(path, input string) (string, error) {
	target := strings.TrimSpace(input)
	if strings.TrimSpace(path) == "" {
		return target, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return target, nil
		}
		return "", err
	}
	var aliases AgentAliases
	if err := yaml.Unmarshal(data, &aliases); err != nil {
		return "", err
	}
	if target == "" {
		target = strings.TrimSpace(aliases.Default)
	}
	if target == "" {
		return "", nil
	}
	if mapped, ok := aliases.Agents[target]; ok && strings.TrimSpace(mapped) != "" {
		return strings.TrimSpace(mapped), nil
	}
	for k, v := range aliases.Agents {
		if strings.EqualFold(strings.TrimSpace(k), target) && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), nil
		}
	}
	return target, nil
}
