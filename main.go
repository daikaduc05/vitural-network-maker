package main

import (
	"flag"
	"log"
)

// main loads config, initializes TUN and UDP, and starts forwarding
func main() {
	cfgPath := flag.String("config", "configs/client_a.json", "path to config json")
	flag.Parse()

	cfg, err := LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	dev, err := NewDevice(cfg)
	if err != nil {
		log.Fatalf("device: %v", err)
	}

	log.Printf("Starting overlay agent: self VIP=%s, PIP=%s, MTU=%d, UDPPort=%d", cfg.Self.VIP, cfg.Self.PIP, cfg.MTU, cfg.UDPPort)

	if err := dev.setupTUN(); err != nil {
		log.Fatalf("setup TUN: %v", err)
	}
	log.Printf("TUN up on VIP %s (tun0)", cfg.Self.VIP)

	if err := dev.setupUDP(cfg.UDPPort); err != nil {
		log.Fatalf("setup UDP: %v", err)
	}
	log.Printf("UDP listening on 0.0.0.0:%d", cfg.UDPPort)

	dev.start()

	select {} // block forever
}