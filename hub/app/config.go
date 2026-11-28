package app

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/jshauns81/library/hub/poll"
)

//go:embed services.example.json
var exampleConfig []byte

type service struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Blurb  string `json:"blurb"`
	URL    string `json:"url"`
	LAN    string `json:"lan"`
	Health string `json:"health"`
	Admin  bool   `json:"admin"`
}

type config struct {
	Title            string                       `json:"title"`
	Services         []service                    `json:"services"`
	IdentityMappings map[string]map[string]string `json:"identity_mappings,omitempty"`
}

func loadConfig(path string) (config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		data = exampleConfig
	} else if err != nil {
		return config{}, err
	}

	cfg := config{Title: "Library"}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return config{}, err
	}
	if cfg.Services == nil {
		return config{}, errors.New("services.json has no \"services\" list")
	}
	return cfg, nil
}

func (c config) probeTargets() []poll.ProbeTarget {
	targets := make([]poll.ProbeTarget, 0, len(c.Services))
	for _, tile := range c.Services {
		targets = append(targets, poll.ProbeTarget{ID: tile.ID, Health: tile.Health})
	}
	return targets
}
