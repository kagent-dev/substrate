//go:build linux

// Copyright 2026 The Agent Substrate Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package atunnel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/vishvananda/netlink"
	"go.ate.dev/substrate/internal/egresspolicy"
	"go.ate.dev/substrate/internal/proto/ateworkerpb"
	"go.ate.dev/substrate/internal/resources"
	"go.ate.dev/substrate/internal/roottest"
	"go.ate.dev/substrate/internal/substratex509"
	"golang.org/x/sys/unix"
)

func TestRegisterFlags(t *testing.T) {
	args := []string{
		"--atunnel-listen-address=:1",
		"--atunnel-connect-listen-address=:2",
		"--atunnel-credential-bundle=cred",
		"--atunnel-trust-bundle=trust",
		"--atunnel-client-identity=client",
		"--atunnel-broker-identity=broker",
		"--atunnel-egress-listen-address=0.0.0.0:3",
		"--atunnel-egress-trust-bundle=egress-trust",
		"--dns-egress-policy=enforce-in-atunnel",
	}
	want := Config{
		ListenAddress:        ":1",
		ConnectListenAddress: ":2",
		CredentialBundle:     "cred",
		TrustBundle:          "trust",
		ClientIdentity:       "client",
		BrokerIdentity:       "broker",
		EgressListenAddress:  "0.0.0.0:3",
		EgressTrustBundle:    "egress-trust",
		DNSEgressPolicy:      egresspolicy.DNSEgressPolicyEnforceInAtunnel,
	}

	std := flag.NewFlagSet("std", flag.ContinueOnError)
	stdCfg := RegisterFlags(std)
	pf := pflag.NewFlagSet("pflag", pflag.ContinueOnError)
	pfCfg := RegisterFlags(pf)

	for name, tc := range map[string]struct {
		cfg   *Config
		parse func([]string) error
	}{
		"flag":  {stdCfg, std.Parse},
		"pflag": {pfCfg, pf.Parse},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.cfg.ListenAddress != ":443" || tc.cfg.ConnectListenAddress != ":8443" || tc.cfg.EgressListenAddress != "0.0.0.0:15001" {
				t.Errorf("unexpected listen defaults: %+v", *tc.cfg)
			}
			if tc.cfg.CredentialBundle == "" || tc.cfg.TrustBundle == "" || tc.cfg.ClientIdentity == "" || tc.cfg.BrokerIdentity == "" || tc.cfg.EgressTrustBundle == "" {
				t.Errorf("unset default: %+v", *tc.cfg)
			}
			if tc.cfg.DNSEgressPolicy != "" {
				t.Errorf("DNSEgressPolicy default = %q, want empty", tc.cfg.DNSEgressPolicy)
			}
			if err := tc.parse(args); err != nil {
				t.Fatal(err)
			}
			if *tc.cfg != want {
				t.Errorf("parsed config = %+v, want %+v", *tc.cfg, want)
			}
		})
	}
}

// testConfig returns a Config over fresh credentials and free loopback ports.
func testConfig(t *testing.T) Config {
	t.Helper()
	cfg, _ := testConfigAndCA(t)
	return cfg
}

// testCA is the self-signed worker certificate in a test Config, which is also
// the Config's trust bundle.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// testConfigAndCA is testConfig, also returning the certificate that both
// authenticates the worker and is the trust bundle.
func testConfigAndCA(t *testing.T) (Config, testCA) {
	t.Helper()
	dir := t.TempDir()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	// Worker certificates name the worker's Pod, which atelet connections need.
	if err := substratex509.AddPodIdentityToCertificate(&substratex509.PodIdentity{
		Namespace: "workers", ServiceAccountName: "default", ServiceAccountUID: "sa-uid",
		PodName: "worker", PodUID: "pod-uid", NodeName: testNodeName, NodeUID: testNodeUID,
	}, template); err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	bundle := filepath.Join(dir, "bundle.pem")
	trust := filepath.Join(dir, "trust.pem")
	if err := os.WriteFile(bundle, append(certPEM, keyPEM...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trust, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	resolvConf := filepath.Join(dir, "resolv.conf")
	if err := os.WriteFile(resolvConf, []byte("nameserver 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := resolvConfPath
	resolvConfPath = resolvConf
	t.Cleanup(func() { resolvConfPath = old })

	return Config{
		ListenAddress:        freeAddress(t),
		ConnectListenAddress: freeAddress(t),
		CredentialBundle:     bundle,
		TrustBundle:          trust,
		ClientIdentity:       "spiffe://cluster.local/ns/ate-system/sa/atenet-router",
		BrokerIdentity:       "spiffe://cluster.local/ns/ate-system/sa/atelet",
		EgressListenAddress:  "0.0.0.0:15001",
		EgressTrustBundle:    trust,
		DNSEgressPolicy:      egresspolicy.DNSEgressPolicyEnforceInAtunnel,
	}, testCA{cert: cert, key: key}
}

// The node the test worker runs on.
const (
	testNodeName = "node"
	testNodeUID  = "node-uid"
)

// freeAddress returns a loopback address nothing is listening on.
func freeAddress(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	return lis.Addr().String()
}

func startTunnel(t *testing.T, cfg Config) *Tunnel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tunnel, err := Start(ctx, cfg, "http://169.254.17.2:80")
	if err != nil {
		t.Fatal(err)
	}
	return tunnel
}

func TestStart(t *testing.T) {
	cfg := testConfig(t)
	tunnel := startTunnel(t, cfg)

	if tunnel.EgressPort != 15001 {
		t.Errorf("EgressPort = %d, want 15001", tunnel.EgressPort)
	}
	if tunnel.Ingress == nil || tunnel.Egress == nil || tunnel.DNSRelay == nil {
		t.Errorf("tunnel is missing a component: %+v", tunnel)
	}
	for _, address := range []string{cfg.ListenAddress, cfg.ConnectListenAddress} {
		conn, err := net.DialTimeout("tcp", address, 5*time.Second)
		if err != nil {
			t.Fatalf("nothing is serving %s: %v", address, err)
		}
		conn.Close()
	}
}

// The worker runs as root without CAP_NET_BIND_SERVICE, and CRI-O starts its
// pod with the port floor at 1024 and /proc/sys read-only. Start lowers the
// floor only for a listener below it, and only when the process cannot bind
// there already. Each case runs in its own mount and network namespaces, so
// the host's mounts and floor stay untouched.
func TestStartPortFloor(t *testing.T) {
	roottest.Require(t, "creates mount and network namespaces")
	const helperEnv = "SUBSTRATE_TEST_ATUNNEL_PORT_FLOOR_HELPER"
	for _, tc := range []struct {
		name string
		// drop lists the capabilities removed from the helper's bounding set.
		drop []uintptr
		test func(t *testing.T)
	}{{
		name: "without CAP_NET_BIND_SERVICE",
		drop: []uintptr{unix.CAP_NET_BIND_SERVICE},
		test: func(t *testing.T) {
			if lis, err := net.Listen("tcp", ":443"); !errors.Is(err, unix.EACCES) {
				if lis != nil {
					lis.Close()
				}
				t.Fatalf("listening on 443 before Start: got %v, want EACCES", err)
			}
			cfg := testConfig(t)
			cfg.ListenAddress = "127.0.0.1:8443"
			cfg.ConnectListenAddress = "127.0.0.1:0"
			startTunnel(t, cfg)
			if got := portFloorValue(t); got != "1024" {
				t.Errorf("floor after listening above it = %s, want 1024", got)
			}
			startTunnelOn443(t)
			if got := portFloorValue(t); got != "0" {
				t.Errorf("floor after listening on 443 = %s, want 0", got)
			}
			checkProcSysReadOnly(t)
			checkServing443(t)
		},
	}, {
		name: "without CAP_NET_BIND_SERVICE, CONNECT on 443",
		drop: []uintptr{unix.CAP_NET_BIND_SERVICE},
		test: func(t *testing.T) {
			cfg := testConfig(t)
			cfg.ListenAddress = "127.0.0.1:8443"
			cfg.ConnectListenAddress = ":443"
			startTunnel(t, cfg)
			if got := portFloorValue(t); got != "0" {
				t.Errorf("floor after listening on 443 = %s, want 0", got)
			}
			checkServing443(t)
		},
	}, {
		name: "with CAP_NET_BIND_SERVICE",
		test: func(t *testing.T) {
			startTunnelOn443(t)
			if got := portFloorValue(t); got != "1024" {
				t.Errorf("floor after listening on 443 = %s, want 1024", got)
			}
			checkServing443(t)
		},
	}, {
		name: "without CAP_SYS_ADMIN",
		drop: []uintptr{unix.CAP_NET_BIND_SERVICE},
		test: func(t *testing.T) {
			// isolatePortFloor needs CAP_SYS_ADMIN, so it goes only now, and
			// only from this thread, which Start runs on until it returns.
			runtime.LockOSThread()
			hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
			var caps [2]unix.CapUserData
			if err := unix.Capget(&hdr, &caps[0]); err != nil {
				t.Fatal(err)
			}
			caps[0].Effective &^= 1 << unix.CAP_SYS_ADMIN
			caps[0].Permitted &^= 1 << unix.CAP_SYS_ADMIN
			if err := unix.Capset(&hdr, &caps[0]); err != nil {
				t.Fatal(err)
			}
			cfg := testConfig(t)
			cfg.ListenAddress = ":443"
			cfg.ConnectListenAddress = "127.0.0.1:0"
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if _, err := Start(ctx, cfg, "http://169.254.17.2:80"); !errors.Is(err, unix.EPERM) {
				t.Fatalf("Start without CAP_SYS_ADMIN: got %v, want EPERM", err)
			}
			if got := portFloorValue(t); got != "1024" {
				t.Errorf("floor after a failed Start = %s, want 1024", got)
			}
			checkProcSysReadOnly(t)
			if conn, err := net.DialTimeout("tcp", "127.0.0.1:443", 5*time.Second); !errors.Is(err, unix.ECONNREFUSED) {
				if conn != nil {
					conn.Close()
				}
				t.Errorf("dialing 443 after a failed Start: got %v, want ECONNREFUSED", err)
			}
		},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			if os.Getenv(helperEnv) == tc.name {
				isolatePortFloor(t)
				tc.test(t)
				return
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			run := "^" + strings.ReplaceAll(regexp.QuoteMeta(t.Name()), "/", "$/^") + "$"
			cmd := exec.Command(binary, "-test.run="+run, "-test.v")
			cmd.Env = append(os.Environ(), helperEnv+"="+tc.name)
			// A new network namespace starts with the floor at 1024.
			cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNS | unix.CLONE_NEWNET}
			var out []byte
			errc := make(chan error, 1)
			go func() {
				// The helper inherits this thread's bounding set. The thread
				// stays locked, so it exits with this goroutine.
				runtime.LockOSThread()
				for _, c := range tc.drop {
					if err := unix.Prctl(unix.PR_CAPBSET_DROP, c, 0, 0, 0); err != nil {
						errc <- err
						return
					}
				}
				var err error
				out, err = cmd.CombinedOutput()
				errc <- err
			}()
			if err := <-errc; err != nil {
				t.Fatalf("isolated port floor test: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
				t.Fatalf("isolated port floor test did not run:\n%s", out)
			}
		})
	}
}

// isolatePortFloor makes /proc/sys read-only, as CRI-O mounts it, in the
// helper's own mount namespace, and brings up its loopback.
func isolatePortFloor(t *testing.T) {
	t.Helper()
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("/proc/sys", "/proc/sys", "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("none", "/proc/sys", "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
	lo, err := netlink.LinkByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	if err := netlink.LinkSetUp(lo); err != nil {
		t.Fatal(err)
	}
	if got := portFloorValue(t); got != "1024" {
		t.Fatalf("floor in a new network namespace = %s, want 1024", got)
	}
}

func startTunnelOn443(t *testing.T) {
	t.Helper()
	cfg := testConfig(t)
	cfg.ListenAddress = ":443"
	cfg.ConnectListenAddress = "127.0.0.1:0"
	startTunnel(t, cfg)
}

func checkProcSysReadOnly(t *testing.T) {
	t.Helper()
	var st unix.Statfs_t
	if err := unix.Statfs("/proc/sys", &st); err != nil {
		t.Fatal(err)
	}
	if st.Flags&unix.ST_RDONLY == 0 {
		t.Error("/proc/sys was left writable")
	}
}

func checkServing443(t *testing.T) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:443", 5*time.Second)
	if err != nil {
		t.Fatalf("nothing is serving 443: %v", err)
	}
	conn.Close()
}

func portFloorValue(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestStartErrors(t *testing.T) {
	inUse, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inUse.Close()

	for name, tc := range map[string]struct {
		edit    func(t *testing.T, cfg *Config)
		wantErr bool
	}{
		"missing dns egress policy": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.DNSEgressPolicy = "" },
			wantErr: true,
		},
		"invalid dns egress policy": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.DNSEgressPolicy = "invalid" },
			wantErr: true,
		},
		"no resolvers": {
			edit: func(t *testing.T, _ *Config) {
				empty := filepath.Join(t.TempDir(), "resolv.conf")
				if err := os.WriteFile(empty, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				resolvConfPath = empty
			},
			wantErr: true,
		},
		"missing credentials": {
			edit:    func(t *testing.T, cfg *Config) { cfg.CredentialBundle = filepath.Join(t.TempDir(), "absent.pem") },
			wantErr: true,
		},
		"no atelet identity": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.BrokerIdentity = "" },
			wantErr: true,
		},
		"ingress address in use": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.ListenAddress = inUse.Addr().String() },
			wantErr: true,
		},
		"CONNECT address in use": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.ConnectListenAddress = inUse.Addr().String() },
			wantErr: true,
		},
		"empty ingress address": {
			edit: func(_ *testing.T, cfg *Config) {
				cfg.ListenAddress = ""
				cfg.ConnectListenAddress = "127.0.0.1:0"
			},
		},
		"empty CONNECT address": {
			edit: func(_ *testing.T, cfg *Config) {
				cfg.ListenAddress = "127.0.0.1:0"
				cfg.ConnectListenAddress = ""
			},
		},
		"egress address without a port": {
			edit:    func(_ *testing.T, cfg *Config) { cfg.EgressListenAddress = "0.0.0.0" },
			wantErr: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			tc.edit(t, &cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := Start(ctx, cfg, "http://169.254.17.2:80")
			if (err != nil) != tc.wantErr {
				t.Fatalf("Start error = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}

	t.Run("bad upstream", func(t *testing.T) {
		_, err := Start(context.Background(), testConfig(t), "http://[::1")
		if err == nil {
			t.Fatalf("Start error = %v, want an error", err)
		}
	})
}

func TestPrepareEgress(t *testing.T) {
	tunnel := &Tunnel{}
	actor := resources.ActorAttribution{Ref: resources.ActorRef{Atespace: "space", Name: "actor"}, UID: "uid"}

	got, err := tunnel.PrepareEgress(context.Background(), actor, nil)
	if err != nil || got != nil {
		t.Errorf("PrepareEgress(nil gateway) = %v, %v; want nil, nil", got, err)
	}
	for name, address := range map[string]string{
		"empty address":   "",
		"missing a port":  "gateway.example",
		"unbalanced port": "[::1",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tunnel.PrepareEgress(context.Background(), actor, &ateworkerpb.EgressGateway{Address: address})
			if err == nil || got != nil {
				t.Errorf("PrepareEgress(%q) = %v, %v; want an error", address, got, err)
			}
		})
	}
}

func TestActivateAndDeactivate(t *testing.T) {
	tunnel := startTunnel(t, testConfig(t))
	ctx := context.Background()
	actor := resources.ActorAttribution{Ref: resources.ActorRef{Atespace: "space", Name: "actor"}, UID: "uid"}
	dial := func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }

	if err := tunnel.ActivateEgress(actor, nil); err != nil {
		t.Fatalf("ActivateEgress without a gateway: %v", err)
	}
	if err := tunnel.ActivateIngress(actor, dial); err != nil {
		t.Fatalf("ActivateIngress: %v", err)
	}
	if err := tunnel.Deactivate(ctx, actor); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	// Deactivating an actor that is not active is not an error.
	if err := tunnel.Deactivate(ctx, actor); err != nil {
		t.Fatalf("second Deactivate: %v", err)
	}

	err := tunnel.ActivateIngress(resources.ActorAttribution{UID: "uid"}, dial)
	if err == nil || !strings.Contains(err.Error(), "while activating actor ingress") {
		t.Fatalf("ActivateIngress with no actor reference = %v, want an ingress error", err)
	}
}
