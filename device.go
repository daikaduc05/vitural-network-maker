package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os/exec"
	"strings"
	"sync"

	"github.com/songgao/water"
	"github.com/vishvananda/netlink"
	"golang.org/x/net/ipv4"
)

// Device represents a running agent instance
// - self: our VIP/PIP
// - peers: mapping table VIP -> PIP for remote peers
// - tun: TUN device for VIP network
// - udpConn: UDP socket for encapsulation

type Device struct {
	self   Peer
	peers  map[string]string // VIP -> PIP
	tun    *water.Interface
	udpConn *net.UDPConn
	mtu    int

	mu sync.RWMutex
}

// NewDevice builds a Device from config
func NewDevice(cfg *Config) (*Device, error) {
	peers := make(map[string]string)
	for _, p := range cfg.Peers {
		peers[p.VIP] = p.PIP
	}
	return &Device{
		self:   cfg.Self,
		peers:  peers,
		mtu:    cfg.MTU,
	}, nil
}

// setupTUN creates a TUN named tun0, assigns VIP, and brings it up.
func (d *Device) setupTUN() error {
	cfg := water.Config{DeviceType: water.TUN}
	cfg.Name = "tun0"
	tun, err := water.New(cfg)
	if err != nil {
		return fmt.Errorf("create TUN: %w", err)
	}
	d.tun = tun

	// Try to use netlink first, fall back to ip command
	link, err := netlink.LinkByName(cfg.Name)
	if err == nil {
		addr, err := netlink.ParseAddr(d.self.VIP + "/24")
		if err != nil { return fmt.Errorf("parse addr: %w", err) }
		_ = netlink.AddrDel(link, addr) // ensure idempotent
		if err := netlink.AddrAdd(link, addr); err != nil && !alreadyExists(err) {
			return fmt.Errorf("assign VIP: %w", err)
		}
		if err := netlink.LinkSetUp(link); err != nil {
			return fmt.Errorf("link up: %w", err)
		}
		return nil
	}

	// Fallback with ip command
	if err := run("ip", "addr", "add", d.self.VIP+"/24", "dev", cfg.Name); err != nil {
		return err
	}
	if err := run("ip", "link", "set", "dev", cfg.Name, "up"); err != nil {
		return err
	}
	return nil
}

func alreadyExists(err error) bool {
	if err == nil { return false }
	// netlink may return file exists
	return strings.Contains(err.Error(), "file exists") || strings.Contains(err.Error(), "exists")
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s failed: %v, out=%s", name, strings.Join(args, " "), err, string(out))
	}
	return nil
}

// setupUDP binds UDP socket for receiving encapsulated packets
func (d *Device) setupUDP(port int) error {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: port}
	c, err := net.ListenUDP("udp", addr)
	if err != nil {
		return fmt.Errorf("listen udp: %w", err)
	}
	d.udpConn = c
	return nil
}

// start launches goroutines for TUN->UDP and UDP->TUN
func (d *Device) start() {
	go d.tunToUDP()
	go d.udpToTun()
}

// tunToUDP reads raw IP packets from TUN, finds peer by dst VIP, wraps in UDP and sends to peer PIP
func (d *Device) tunToUDP() {
	buf := make([]byte, d.mtu+100)
	for {
		n, err := d.tun.Read(buf)
		if err != nil {
			log.Printf("TUN read error: %v", err)
			return
		}
		pkt := buf[:n]

		// Parse IPv4 header minimally
		iph, payload, err := parseIPv4(pkt)
		if err != nil {
			log.Printf("drop non-ipv4: %v", err)
			continue
		}

		dstVIP := iph.Dst.String()
		srcVIP := iph.Src.String()

		if srcVIP != d.self.VIP {
			// Allow if kernel sets src to VIP; otherwise warn
		}

		pip := d.lookupPIP(dstVIP)
		if pip == "" {
			// Not destined to known peer; ignore
			continue
		}

		// Send entire original IP packet (header+payload)
		if err := d.sendToPeer(pip, pkt); err != nil {
			log.Printf("send to %s failed: %v", pip, err)
			continue
		}
		_ = payload // currently unused; kept to show parsing worked
	}
}

// udpToTun reads UDP encapsulated IP packets and writes into TUN
func (d *Device) udpToTun() {
	buf := make([]byte, d.mtu+200)
	for {
		n, raddr, err := d.udpConn.ReadFromUDP(buf)
		if err != nil {
			log.Printf("UDP read error: %v", err)
			return
		}
		pkt := buf[:n]

		// Optionally validate sender by matching raddr with known PIP list
		if !d.isKnownPIP(raddr) {
			log.Printf("packet from unknown %v ignored", raddr)
			continue
		}

		// Basic sanity: check it looks like IPv4 packet
		if _, _, err := parseIPv4(pkt); err != nil {
			log.Printf("invalid inner ip from %v: %v", raddr, err)
			continue
		}

		_, err = d.tun.Write(pkt)
		if err != nil {
			log.Printf("TUN write error: %v", err)
			continue
		}
	}
}

func (d *Device) sendToPeer(pip string, b []byte) error {
	addr, err := net.ResolveUDPAddr("udp", pip)
	if err != nil { return err }
	_, err = d.udpConn.WriteToUDP(b, addr)
	return err
}

func (d *Device) lookupPIP(vip string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.peers[vip]
}

func (d *Device) isKnownPIP(raddr *net.UDPAddr) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	pip := raddr.IP.String()
	port := raddr.Port
	for _, p := range d.peers {
		// p is like "host:port"
		h, sp, ok := strings.Cut(p, ":")
		if !ok { continue }
		if h == pip {
			// If port matches, accept. If not, still accept (NAT may change port).
			_ = port
			_ = sp
			return true
		}
	}
	// also allow from our configured self.PIP host
	h, _, _ := strings.Cut(d.self.PIP, ":")
	return h == pip
}

// parseIPv4 parses the IP header using golang.org/x/net/ipv4
func parseIPv4(b []byte) (*ipv4.Header, []byte, error) {
	h, err := ipv4.ParseHeader(b)
	if err != nil {
		return nil, nil, err
	}
	ihl := h.Len
	if ihl > len(b) { return nil, nil, errors.New("short packet") }
	return h, b[ihl:], nil
}