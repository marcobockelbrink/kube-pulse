//go:build e2e

package e2e

// Invitation enrollment against the agent deployed by hack/dev/docker-lab.sh:
//
//	hack/dev-certs.sh <certs-dir>     # enrollment CA must permit "invite" (agent v0.5.0+ certs dir)
//	KP_INVITES=1 hack/dev/docker-lab.sh install <kubeconfig> <certs-dir> <image-ref>
//	hack/dev/docker-lab.sh forward <kubeconfig>        # keep running; 127.0.0.1:19090 and :19443
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig> KUBE_PULSE_E2E_CERTS=<certs-dir> \
//	KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
//	go test -tags e2e -run 'TestInvitationEndToEnd|TestSerialRevocationEndToEnd' -v ./test/e2e/
//
// No OIDC login and no passwords: the invitation is the credential. The tests
// write only to context admin@docker-lab, use a fresh person name per run
// ("e2e-<random>") and remove everything they created (invitations, the
// person's ClusterRoleBinding, Revocations) even when they fail. Neither the
// invitation code, the link, key material nor a full device id is logged.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/cli"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
)

const (
	labNamespace  = "kube-pulse"
	agentSelector = "app.kubernetes.io/name=kube-pulse"
	deviceLife    = 30 * 24 * time.Hour
)

var deviceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// inviteLab is the shared setup of the invitation tests.
type inviteLab struct {
	t                     *testing.T
	ctx                   context.Context
	pulseAddr, enrollAddr string
	serverCA, certs       string
	caSum                 [32]byte // SHA-256 of the dev server CA (DER), as in the setup link
	enrollTLS             *tls.Config
	inv                   cli.Invites
	dyn                   dynamic.Interface
	kube                  kubernetes.Interface
}

// newInviteLab skips unless the environment is set, refuses any context but
// admin@docker-lab, and logs how many agent replicas run.
func newInviteLab(t *testing.T, timeout time.Duration) *inviteLab {
	t.Helper()
	pulseAddr, enrollAddr := env(t, "KUBE_PULSE_E2E_PULSE_ADDR"), env(t, "KUBE_PULSE_E2E_ENROLL_ADDR")
	kubeconfig := env(t, "KUBE_PULSE_E2E_KUBECONFIG")
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel) // registered first: runs after the cleanups that still use the cluster

	restCfg, err := dockerLabConfig(kubeconfig) // pins admin@docker-lab, rejects a kubeconfig without it
	if err != nil {
		t.Fatal(err)
	}
	l := &inviteLab{t: t, ctx: ctx, pulseAddr: pulseAddr, enrollAddr: enrollAddr, certs: certs,
		serverCA: filepath.Join(certs, "server-ca.crt")}
	l.kube = kubernetes.NewForConfigOrDie(restCfg)
	l.dyn = dynamic.NewForConfigOrDie(restCfg)
	l.inv = cli.Invites{Dyn: l.dyn, Kube: l.kube, Namespace: labNamespace}

	caPEM, err := os.ReadFile(l.serverCA)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(caPEM)
	if block == nil {
		t.Fatalf("%s: no PEM certificate", l.serverCA)
	}
	l.caSum = sha256.Sum256(block.Bytes)
	if l.enrollTLS, err = cli.ServerTLS(l.serverCA, "localhost", nil); err != nil { // no client certificate
		t.Fatal(err)
	}
	l.logReplicas()
	return l
}

// logReplicas lists the agent pods. The existing e2e tests reach the agent only
// through the Service port-forward, which pins one pod, so only that one
// replica is exercised; the other one sees changes through its own watch.
func (l *inviteLab) logReplicas() {
	pods, err := l.kube.CoreV1().Pods(labNamespace).List(l.ctx, metav1.ListOptions{LabelSelector: agentSelector})
	if err != nil {
		l.t.Logf("agent pods: cannot list: %v", err)
		return
	}
	l.t.Logf("agent replicas: %d pod(s) with %s in %s; the port-forward reaches one of them, so one replica was exercised",
		len(pods.Items), agentSelector, labNamespace)
}

// person returns a fresh valid person name and removes everything of that
// person at the end (all invitations, the CLI-created binding).
func (l *inviteLab) person() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		l.t.Fatal(err)
	}
	p := "e2e-" + hex.EncodeToString(b)
	if !invite.ValidPerson(p) {
		l.t.Fatalf("generated person %q is invalid", p)
	}
	l.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := l.inv.Revoke(ctx, p, cli.RevokeSelector{}); err != nil {
			l.t.Errorf("cleanup: revoke all of %s: %v", p, err)
		}
	})
	return p
}

// invitation is what the phone gets out of the link.
type invitation struct {
	id      string
	code    []byte
	binding cli.BindingResult
}

// invite creates an invitation like "kubepulse invite <person>" does (the
// library function the command calls; the link is built and parsed as the
// command and the phone do) and returns what the link carries.
func (l *inviteLab) invite(person string, binding bool) invitation {
	l.t.Helper()
	n, err := l.inv.Create(l.ctx, person, 10*time.Minute, binding)
	if err != nil {
		l.t.Fatalf("create invitation for %s: %v", person, err)
	}
	l.t.Cleanup(func() { // by name, in case the person-wide revoke cannot run
		_ = l.dyn.Resource(cli.InvitationsGVR).Namespace(labNamespace).Delete(context.Background(), n.ID, metav1.DeleteOptions{})
	})
	link, err := setuplink.Build(setuplink.Link{Name: "kube-pulse e2e", Addr: l.pulseAddr, EnrollAddr: l.enrollAddr,
		CASHA256: l.caSum, Person: person, InviteID: n.ID, InviteCode: n.Code})
	if err != nil {
		l.t.Fatalf("build setup link: %v", err)
	}
	got, err := setuplink.Parse(link)
	if err != nil {
		l.t.Fatalf("parse setup link: %v", err)
	}
	if got.Person != person || got.InviteID != n.ID || !bytes.Equal(got.InviteCode, n.Code) || len(got.InviteCode) != 32 ||
		got.Addr != l.pulseAddr || got.EnrollAddr != l.enrollAddr || got.CASHA256 != l.caSum {
		l.t.Fatalf("link does not carry what was created (person %q, id %q)", got.Person, got.InviteID)
	}
	return invitation{id: got.InviteID, code: got.InviteCode, binding: n.Binding}
}

// object fetches the Invitation from the cluster.
func (l *inviteLab) object(id string) *unstructured.Unstructured {
	l.t.Helper()
	u, err := l.dyn.Resource(cli.InvitationsGVR).Namespace(labNamespace).Get(l.ctx, id, metav1.GetOptions{})
	if err != nil {
		l.t.Fatalf("get invitation %s: %v", id, err)
	}
	return u
}

// parsed is the agent's view of the Invitation in the cluster.
func (l *inviteLab) parsed(id string) invite.Invitation {
	l.t.Helper()
	inv, err := invite.Parse(l.object(id))
	if err != nil {
		l.t.Fatalf("invitation %s does not parse: %v", id, err)
	}
	return inv
}

// newCSR returns a fresh P-256 key and a CSR for it.
func newCSR(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, csr
}

// redeem calls RedeemInvitation on the enrollment port: TLS with the dev server
// CA, no client certificate, no authorization metadata.
func (l *inviteLab) redeem(id string, code, csr []byte) (*kubepulsev1.RedeemInvitationResponse, error) {
	conn, err := grpc.NewClient(l.enrollAddr, grpc.WithTransportCredentials(credentials.NewTLS(l.enrollTLS)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(l.ctx, 20*time.Second)
	defer cancel()
	return kubepulsev1.NewEnrollServiceClient(conn).RedeemInvitation(ctx,
		&kubepulsev1.RedeemInvitationRequest{CsrDer: csr, InvitationId: id, Code: code})
}

// redeemSettled redeems like redeem, but for up to 15 s retries the answers a
// just-created invitation can get while the serving replica's watch has not
// seen it yet (Unavailable, or invite_invalid for an unknown id). A failed
// redemption never uses up the code, so retrying is safe. It logs how many
// retries it took.
func (l *inviteLab) redeemSettled(id string, code, csr []byte) (*kubepulsev1.RedeemInvitationResponse, error) {
	l.t.Helper()
	var resp *kubepulsev1.RedeemInvitationResponse
	var err error
	retries := 0
	for deadline := time.Now().Add(15 * time.Second); ; retries++ {
		resp, err = l.redeem(id, code, csr)
		if err == nil || time.Now().After(deadline) || !(status.Code(err) == codes.Unavailable || isStatus(err, codes.PermissionDenied, "invite_invalid")) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	l.t.Logf("redeem answered after %d retr(ies) while the invitation propagated", retries)
	return resp, err
}

func isStatus(err error, code codes.Code, msg string) bool {
	return status.Code(err) == code && status.Convert(err).Message() == msg
}

func wantStatus(t *testing.T, what string, err error, code codes.Code, msg string) {
	t.Helper()
	if !isStatus(err, code, msg) {
		t.Fatalf("%s: want %s %q, got %v", what, code, msg, err)
	}
}

// device is a redeemed device: key plus chain, and the TLS config using them.
type device struct {
	key   *ecdsa.PrivateKey
	chain [][]byte
	id    string
	tls   *tls.Config
}

func (l *inviteLab) newDevice(key *ecdsa.PrivateKey, resp *kubepulsev1.RedeemInvitationResponse) device {
	l.t.Helper()
	cert := tls.Certificate{Certificate: resp.GetCertificateChainDer(), PrivateKey: key}
	cfg, err := cli.ServerTLS(l.serverCA, "localhost", &cert)
	if err != nil {
		l.t.Fatal(err)
	}
	return device{key: key, chain: resp.GetCertificateChainDer(), id: resp.GetDeviceId(), tls: cfg}
}

func (d device) short() string { return d.id[:8] }

func (d device) leaf(t *testing.T) *x509.Certificate {
	t.Helper()
	leaf, err := x509.ParseCertificate(d.chain[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// pulseConn dials the pulse port with the given TLS config.
func (l *inviteLab) pulseConn(tc *tls.Config) *grpc.ClientConn {
	l.t.Helper()
	conn, err := grpc.NewClient(l.pulseAddr, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// getPulse calls GetPulse once; bearer "" sends no authorization metadata.
func (l *inviteLab) getPulse(tc *tls.Config, bearer string) (*kubepulsev1.Pulse, error) {
	l.t.Helper()
	conn := l.pulseConn(tc)
	// Close at once: the retry loops call this many times, and connections left
	// open until the end of the test run into the agent's per-IP connection limit
	// (the port-forward then loses its connection to the pod).
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(l.ctx, 15*time.Second)
	defer cancel()
	if bearer != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+bearer)
	}
	return kubepulsev1.NewPulseServiceClient(conn).GetPulse(ctx, &kubepulsev1.GetPulseRequest{})
}

// getPulseSettled retries for up to timeout while the answer is Unavailable
// (the replica that serves the call may not have seen the entry yet) and
// returns the number of retries.
func (l *inviteLab) getPulseSettled(tc *tls.Config, bearer string, timeout time.Duration) (*kubepulsev1.Pulse, error, int) {
	l.t.Helper()
	retries := 0
	for deadline := time.Now().Add(timeout); ; retries++ {
		p, err := l.getPulse(tc, bearer)
		if status.Code(err) != codes.Unavailable || time.Now().After(deadline) {
			return p, err, retries
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitDenied calls GetPulse until it is refused (a call that still succeeds, or
// is Unavailable, is retried) and returns the refusal and the time it took.
func (l *inviteLab) waitDenied(tc *tls.Config, timeout time.Duration) (error, time.Duration) {
	l.t.Helper()
	start := time.Now()
	for {
		_, err := l.getPulse(tc, "")
		if err != nil && status.Code(err) != codes.Unavailable {
			return err, time.Since(start)
		}
		if time.Since(start) > timeout {
			return err, time.Since(start) // nil: still served; Unavailable: never answered
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// redeemFresh creates an invitation for person and redeems it with a new key.
func (l *inviteLab) redeemFresh(person string, binding bool) (invitation, device, *kubepulsev1.RedeemInvitationResponse) {
	l.t.Helper()
	in := l.invite(person, binding)
	key, csr := newCSR(l.t)
	resp, err := l.redeemSettled(in.id, in.code, csr)
	if err != nil {
		l.t.Fatalf("redeem: %v", err)
	}
	return in, l.newDevice(key, resp), resp
}

// stage runs fn as a subtest; a failed stage stops the test, because the
// later stages build on it.
func stage(t *testing.T, name string, fn func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, fn) {
		t.FailNow()
	}
}

func TestInvitationEndToEnd(t *testing.T) {
	l := newInviteLab(t, 4*time.Minute)
	person := l.person()
	t.Logf("person %s", person)

	var first invitation
	var dev device
	var resp *kubepulsev1.RedeemInvitationResponse
	var key *ecdsa.PrivateKey
	redeemStart := time.Time{}

	stage(t, "a_invite", func(t *testing.T) {
		first = l.invite(person, true)
		if first.binding != cli.BindingCreated {
			t.Errorf("binding result = %v, want BindingCreated (is a binding for a previous run left?)", first.binding)
		}
		if _, err := l.kube.RbacV1().ClusterRoleBindings().Get(l.ctx, cli.BindingName(person), metav1.GetOptions{}); err != nil {
			t.Errorf("binding %s: %v", cli.BindingName(person), err)
		}
		// the cluster holds only the hash of the code, in no encoding
		u := l.object(first.id)
		raw, err := json.Marshal(u.Object)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(first.code)
		if h, _, _ := unstructured.NestedString(u.Object, "spec", "codeHash"); h != hex.EncodeToString(sum[:]) {
			t.Errorf("spec.codeHash is not the SHA-256 of the code")
		}
		for name, enc := range map[string]string{
			"hex":          hex.EncodeToString(first.code),
			"base64":       base64.StdEncoding.EncodeToString(first.code),
			"base64-raw":   base64.RawStdEncoding.EncodeToString(first.code),
			"base64url":    base64.URLEncoding.EncodeToString(first.code),
			"base64url-nr": base64.RawURLEncoding.EncodeToString(first.code),
		} {
			if strings.Contains(string(raw), enc) {
				t.Errorf("the Invitation object contains the code (%s encoded)", name)
			}
		}
		if got := l.parsed(first.id); !got.RedeemedAt.IsZero() || got.DeviceID != "" || got.CertSHA256 != "" {
			t.Errorf("a new invitation must have an empty status")
		}
	})

	stage(t, "b_redeem", func(t *testing.T) {
		var csr []byte
		key, csr = newCSR(t)
		redeemStart = time.Now()
		var err error
		resp, err = l.redeemSettled(first.id, first.code, csr)
		if err != nil {
			t.Fatalf("redeem: %v", err)
		}
		dev = l.newDevice(key, resp)

		if len(dev.chain) < 2 {
			t.Fatalf("chain has %d certificates, want leaf and enrollment CA", len(dev.chain))
		}
		if resp.GetPerson() != person {
			t.Errorf("response person = %q, want %q", resp.GetPerson(), person)
		}
		if !deviceIDPattern.MatchString(dev.id) {
			t.Fatalf("device id is not 32 lowercase hex characters (length %d)", len(dev.id))
		}
		leaf := dev.leaf(t)
		ca, err := x509.ParseCertificate(dev.chain[1])
		if err != nil {
			t.Fatal(err)
		}
		rootPEM, err := os.ReadFile(filepath.Join(l.certs, "ca.crt"))
		if err != nil {
			t.Fatal(err)
		}
		roots, inter := x509.NewCertPool(), x509.NewCertPool()
		if !roots.AppendCertsFromPEM(rootPEM) {
			t.Fatal("ca.crt: no certificate")
		}
		inter.AddCert(ca)
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			t.Errorf("chain does not verify to the client root for clientAuth: %v", err)
		}
		if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "kubepulse-invite://invite/"+person+"/"+dev.id {
			t.Errorf("leaf URIs = %v, want exactly kubepulse-invite://invite/%s/<device %s…>", leaf.URIs, person, dev.short())
		}
		if len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.IPAddresses) != 0 {
			t.Errorf("leaf has SANs besides the URI")
		}
		if !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
			t.Errorf("EKU = %v, want exactly clientAuth", leaf.ExtKeyUsage)
		}
		if pub, ok := leaf.PublicKey.(*ecdsa.PublicKey); !ok || !pub.Equal(&key.PublicKey) {
			t.Errorf("leaf does not carry the key of the CSR")
		}
		want := time.Now().Add(deviceLife)
		if ca.NotAfter.Before(want) {
			want = ca.NotAfter // capped by the enrollment CA
		}
		if d := leaf.NotAfter.Sub(want); d < -5*time.Minute || d > 5*time.Minute {
			t.Errorf("leaf NotAfter %s is %v off the expected %s (30 days or the enrollment CA's end)", leaf.NotAfter, d, want)
		}
		if leaf.NotAfter.After(ca.NotAfter) {
			t.Errorf("leaf outlives the enrollment CA")
		}
		if resp.GetNotAfter().AsTime().Unix() != leaf.NotAfter.Unix() {
			t.Errorf("response not_after differs from the leaf's NotAfter")
		}

		st := l.parsed(first.id)
		sum := sha256.Sum256(leaf.Raw)
		if st.RedeemedAt.IsZero() || st.RedeemedAt.Before(redeemStart.Add(-time.Minute)) || st.RedeemedAt.After(time.Now().Add(time.Minute)) {
			t.Errorf("status.redeemedAt = %v, want about now", st.RedeemedAt)
		}
		if st.DeviceID != dev.id {
			t.Errorf("status.deviceID does not match the response")
		}
		if st.CertSHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("status.certSHA256 is not the SHA-256 of the returned leaf")
		}
		if st.CertNotAfter.Unix() != leaf.NotAfter.Unix() {
			t.Errorf("status.certNotAfter = %v, want the leaf's NotAfter", st.CertNotAfter)
		}
		t.Logf("redeemed: device %s…", dev.short())
	})

	stage(t, "c_pulse_without_token", func(t *testing.T) {
		p, err, retries := l.getPulseSettled(dev.tls, "", 30*time.Second)
		t.Logf("GetPulse with certificate only: %d Unavailable retr(ies) until the replica knew the entry", retries)
		if err != nil {
			t.Fatalf("GetPulse without token: %v", err)
		}
		if p.GetTimestamp() == nil || time.Since(p.GetTimestamp().AsTime()) > 5*time.Minute || p.GetNodesTotal() == 0 ||
			p.GetStatus() == kubepulsev1.Status_STATUS_UNSPECIFIED {
			t.Errorf("implausible pulse: timestamp=%v nodes=%d status=%s", p.GetTimestamp().AsTime(), p.GetNodesTotal(), p.GetStatus())
		}
		_, err, _ = l.getPulseSettled(dev.tls, "x", 30*time.Second)
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("GetPulse with an Authorization header and an invite certificate: want PermissionDenied, got %v", err)
		}
	})

	stage(t, "d_second_redeem_and_wrong_code", func(t *testing.T) {
		_, csr2 := newCSR(t)
		_, err := l.redeem(first.id, first.code, csr2)
		wantStatus(t, "second redeem of the same invitation", err, codes.PermissionDenied, "invite_invalid")

		// A second invitation of the same person (the binding exists already),
		// redeemed with a wrong code. The answer is the same for unknown,
		// used, expired and wrong-code invitations by design; the pause lets
		// the replica see the new invitation, so it is the code that is wrong.
		second := l.invite(person, true)
		if second.binding != cli.BindingExisted {
			t.Errorf("second invitation: binding result = %v, want BindingExisted", second.binding)
		}
		time.Sleep(3 * time.Second)
		bad := slices.Clone(second.code)
		bad[0] ^= 0xff
		_, csr3 := newCSR(t)
		_, errWrong := l.redeem(second.id, bad, csr3)
		wantStatus(t, "wrong code", errWrong, codes.PermissionDenied, "invite_invalid")
		_, errUsed := l.redeem(first.id, first.code, csr3)
		if status.Code(errWrong) != status.Code(errUsed) || status.Convert(errWrong).Message() != status.Convert(errUsed).Message() {
			t.Errorf("wrong code and used invitation are told apart: %v vs %v", errWrong, errUsed)
		}
		if got := l.parsed(second.id); !got.RedeemedAt.IsZero() || got.DeviceID != "" || got.CertSHA256 != "" {
			t.Errorf("the second invitation must stay open after a wrong code")
		}
	})

	stage(t, "e_stream_and_revoke", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(l.ctx, time.Minute)
		defer cancel()
		stream, err := kubepulsev1.NewPulseServiceClient(l.pulseConn(dev.tls)).WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
		if err != nil {
			t.Fatalf("WatchPulse: %v", err)
		}
		if _, err := stream.Recv(); err != nil {
			t.Fatalf("first stream message: %v", err)
		}

		// "kubepulse invite revoke <person> --device <first 8 characters>"
		res, err := l.inv.Revoke(l.ctx, person, cli.RevokeSelector{Device: dev.short()})
		if err != nil {
			t.Fatalf("revoke --device: %v", err)
		}
		if res.Binding != cli.BindingKept || res.Device != dev.id || len(res.Deleted) != 1 || res.Deleted[0] != first.id {
			t.Errorf("revoke --device result: deleted %v, binding outcome %v (want the one redeemed invitation deleted, binding kept)", res.Deleted, res.Binding)
		}
		start := time.Now()

		// The serving replica sees the deletion through its watch and ends
		// the stream at once. A replica that does not serve this port-forward
		// would learn of it from its own watch too, but if that watch were
		// down, its bound is the 5-minute recheck - not exercised here.
		type end struct {
			err error
			at  time.Duration
		}
		ended := make(chan end, 1)
		go func() {
			for {
				if _, err := stream.Recv(); err != nil {
					ended <- end{err, time.Since(start)}
					return
				}
			}
		}()
		select {
		case e := <-ended:
			wantStatus(t, "stream after revoke", e.err, codes.PermissionDenied, "revoked")
			t.Logf("stream ended %v after the revoke", e.at.Round(10*time.Millisecond))
			if e.at > 15*time.Second {
				t.Errorf("stream ended after %v, want within 15s", e.at)
			}
		case <-time.After(15 * time.Second):
			cancel()
			t.Fatalf("stream still open 15s after the revoke")
		}

		// A certificate younger than about two minutes whose entry is gone gets
		// Unavailable first (the agent cannot tell a deleted entry from one a
		// replica has not seen yet); after that window the answer is "revoked".
		// The call is refused the whole time.
		err, took := l.waitDenied(dev.tls, 4*time.Minute)
		t.Logf("GetPulse answered \"revoked\" %v after the revoke", took.Round(10*time.Millisecond))
		wantStatus(t, "GetPulse after revoke", err, codes.PermissionDenied, "revoked")

		if _, err := l.kube.RbacV1().ClusterRoleBindings().Get(l.ctx, cli.BindingName(person), metav1.GetOptions{}); err != nil {
			t.Errorf("binding must stay after --device: %v", err)
		}
		// "kubepulse invite revoke <person>": the second (open) invitation and the binding go
		res, err = l.inv.Revoke(l.ctx, person, cli.RevokeSelector{})
		if err != nil {
			t.Fatalf("revoke person: %v", err)
		}
		if res.Binding != cli.BindingDeleted || len(res.Deleted) != 1 {
			t.Errorf("revoke person: deleted %v, binding outcome %v (want the open invitation deleted and the binding deleted)", res.Deleted, res.Binding)
		}
		if _, err := l.kube.RbacV1().ClusterRoleBindings().Get(l.ctx, cli.BindingName(person), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("binding must be gone after revoking the person, got %v", err)
		}
	})

	stage(t, "f_access_denied_without_binding", func(t *testing.T) {
		lonely := l.person() // no binding exists for this person
		in := l.invite(lonely, false)
		if in.binding != cli.BindingSkipped {
			t.Errorf("binding result = %v, want BindingSkipped", in.binding)
		}
		_, csr := newCSR(t)
		var err error
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(500 * time.Millisecond) {
			// invite_invalid here means the replica has not seen the invitation yet
			if _, err = l.redeem(in.id, in.code, csr); (!isStatus(err, codes.PermissionDenied, "invite_invalid") && status.Code(err) != codes.Unavailable) || time.Now().After(deadline) {
				break
			}
		}
		wantStatus(t, "redeem for a person without binding", err, codes.PermissionDenied, "access_denied")
		if got := l.parsed(in.id); !got.RedeemedAt.IsZero() || got.DeviceID != "" || got.CertSHA256 != "" {
			t.Errorf("the invitation must stay open after access_denied")
		}
	})
}

// TestSerialRevocationEndToEnd blocks one device certificate by its serial, as
// "kubepulse device revoke <serial>" does, and checks that the agent then
// refuses it.
func TestSerialRevocationEndToEnd(t *testing.T) {
	l := newInviteLab(t, 3*time.Minute)
	person := l.person()
	_, dev, _ := l.redeemFresh(person, true)
	if _, err, retries := l.getPulseSettled(dev.tls, "", 30*time.Second); err != nil {
		t.Fatalf("GetPulse before the revocation: %v", err)
	} else {
		t.Logf("device %s… works (%d retr(ies))", dev.short(), retries)
	}

	// cmd/kubepulse (package main) cannot be imported: create the Revocation
	// exactly like runDevice does (name "rev-<serial>" cut to 63 characters).
	serial, ok := invite.NormalizeSerial(dev.leaf(t).SerialNumber.Text(16))
	if !ok {
		t.Fatalf("serial of the leaf is not a valid serial")
	}
	name := "rev-" + serial
	if len(name) > 63 {
		name = name[:63]
	}
	res := l.dyn.Resource(invite.RevocationsGVR).Namespace(labNamespace)
	t.Cleanup(func() {
		if err := res.Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("cleanup: delete revocation %s: %v", name, err)
		}
	})
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": invite.RevocationsGVR.GroupVersion().String(),
		"kind":       "Revocation",
		"metadata":   map[string]any{"name": name, "namespace": labNamespace},
		"spec":       map[string]any{"serial": serial, "expiresAt": time.Now().Add(time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)},
	}}
	if _, err := res.Create(l.ctx, obj, metav1.CreateOptions{FieldManager: cli.FieldManager}); err != nil {
		if errors.Is(err, context.Canceled) || apierrors.IsNotFound(err) {
			t.Fatalf("create revocation (CRD installed? use KP_INVITES=1 with docker-lab.sh install): %v", err)
		}
		t.Fatalf("create revocation: %v", err)
	}
	err, took := l.waitDenied(dev.tls, 15*time.Second)
	t.Logf("GetPulse refused %v after the revocation", took.Round(10*time.Millisecond))
	wantStatus(t, "GetPulse with a revoked serial", err, codes.PermissionDenied, "revoked")
}
