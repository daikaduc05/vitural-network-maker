package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// Peer represents a remote node mapping VIP <-> PIP
// VIP: virtual IP (address only)
// PIP: public reachable address host:port
// Example VIP: 10.0.0.2, PIP: 192.168.1.11:4000

type Peer struct {
	VIP string `json:"vip"`
	PIP string `json:"pip"`
}

// Config is loaded from JSON file
// self.vip and self.pip describe this node

type Config struct {
	Self    Peer   `json:"self"`
	Peers   []Peer `json:"peers"`
	MTU     int    `json:"mtu"`
	UDPPort int    `json:"udp_port"`
}

func LoadConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	var c Config
	if err := json.NewDecoder(f).Decode(&c); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if c.MTU == 0 {
		c.MTU = 1400
	}
	if c.UDPPort == 0 {
		c.UDPPort = 51820
	}
	return &c, nil
}