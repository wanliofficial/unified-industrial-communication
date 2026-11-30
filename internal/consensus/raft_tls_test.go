package consensus

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/raft"
)

// 本文件验证 raft 节点间传输的 TLS 化（等保 2.0 控制点 1.5 a) 传输保密性）：
//
//   - TestTLSStreamLayerMutualAuth：直接对 TLS stream layer 做 mTLS 双向认证验证
//     （合法握手成功、客户端不信任服务端 CA 失败、服务端不信任客户端 CA 失败）；
//   - TestClusterTransportTLS：用真实 TCP + mTLS 拉起三节点集群，完成选主 + 日志复制。
//
// 证书用测试内自建的 CA 签发（见 testCA）：每节点一张带 ServerAuth+ClientAuth EKU
// 的叶子证书，RootCAs/ClientCAs 只放 CA 证书本身（信任「同 CA 签发」），这是 mTLS
// 的标准形态——链路由叶子向 CA 构建，不把叶子直接塞进信任池。

// testCA 是一个测试内自建的 CA，用来签发各节点证书。
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	// pool 只含 CA 证书本身：作为 RootCAs/ClientCAs，验证「叶子→CA」这条链。
	pool *x509.CertPool
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "uic-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CA cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &testCA{cert: cert, key: key, pool: pool}
}

// issueLeaf 用 CA 给某节点签一张带 ServerAuth+ClientAuth EKU、SAN=host 的叶子证书，
// 返回对应的 tls.Certificate。叶子不进任何信任池——它靠签发它的 CA 被信任。
func (ca *testCA) issueLeaf(t *testing.T, host string, serial int64) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{host},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// dialManual 用任意客户端配置直连 addr 完成 TLS 握手，用于精确注入不同的客户端
// 信任/出示证书组合。握手失败返回 error，成功返回可读写的 conn。
func dialManual(addr, host string, clientCfg *tls.Config, timeout time.Duration) (net.Conn, error) {
	raw, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	cfg := clientCfg.Clone()
	cfg.ServerName = host
	tlsConn := tls.Client(raw, cfg)
	_ = tlsConn.SetDeadline(time.Now().Add(timeout))
	if err := tlsConn.Handshake(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	_ = tlsConn.SetDeadline(time.Time{})
	return tlsConn, nil
}

// TestTLSStreamLayerMutualAuth 直接对 TLS 传输做 mTLS 双向认证验证：
//
//   - 合法客户端（信任 CA + 出示同 CA 签发的客户端证书）：握手成功，双向都能读写；
//   - 客户端不信任服务端 CA（RootCAs 用空池，信任不到该 CA）：客户端校验失败；
//   - 服务端不信任客户端 CA（ClientCAs 用空池）：服务端握手在 Accept 处失败。
//
// 这三条是「集群传输不能退化为明文或单向 TLS」的核心断言：少了任何一侧校验，
// 链路都能被冒充或窃听。
func TestTLSStreamLayerMutualAuth(t *testing.T) {
	const host = "127.0.0.1"
	ca := newTestCA(t)
	caPool := ca.pool

	// 服务端节点证书 + mTLS 服务端半边（要求并验证客户端证书）。
	srvLeaf := ca.issueLeaf(t, host, 1)
	srvCfg := &tls.Config{
		Certificates: []tls.Certificate{srvLeaf},
		RootCAs:      caPool,
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}

	stream, err := newTLSStreamLayer("127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatalf("newTLSStreamLayer: %v", err)
	}
	defer stream.Close()
	addr := stream.Addr().String()

	// Accept 一侧：tls.Listener 在 Accept 内部完成服务端握手，失败即以 error 返回。
	// 握手成功后读出客户端写来的数据，证明双向都通。
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := stream.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		defer conn.Close()
		buf := make([]byte, 5)
		_, err = io.ReadFull(conn, buf)
		acceptErr <- err
	}()

	validClient := func() *tls.Config {
		return &tls.Config{
			Certificates: []tls.Certificate{ca.issueLeaf(t, host, 2)},
			RootCAs:      caPool,
			MinVersion:   tls.VersionTLS12,
		}
	}

	// 合法客户端：握手成功，写出数据被服务端读到。
	conn, err := dialManual(addr, host, validClient(), 3*time.Second)
	if err != nil {
		t.Fatalf("mutual tls dial failed: %v", err)
	}
	if _, err := conn.Write([]byte("ping!")); err != nil {
		t.Fatalf("write over tls: %v", err)
	}
	_ = conn.Close()
	select {
	case err := <-acceptErr:
		if err != nil {
			t.Fatalf("server side handshake/echo failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server never accepted a valid client")
	}

	// 客户端不信任服务端 CA：RootCAs 用空池 → 客户端无法把服务端证书链到受信 CA
	// → 客户端校验失败。
	if _, err := dialManual(addr, host, &tls.Config{
		Certificates: []tls.Certificate{ca.issueLeaf(t, host, 3)},
		RootCAs:      x509.NewCertPool(),
		MinVersion:   tls.VersionTLS12,
	}, 3*time.Second); err == nil {
		t.Fatal("client must reject server with untrusted CA")
	}

	// 服务端不信任客户端 CA：另起一个服务端，ClientCAs 指向「另一个 CA」的池——
	// 客户端出示的证书链不到该池 → 服务端握手在 Accept 处失败。
	otherCA := newTestCA(t)
	srvNoClientCA := &tls.Config{
		Certificates: []tls.Certificate{ca.issueLeaf(t, host, 4)},
		RootCAs:      caPool,
		ClientCAs:    otherCA.pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	stream2, err := newTLSStreamLayer("127.0.0.1:0", srvNoClientCA)
	if err != nil {
		t.Fatalf("newTLSStreamLayer(2): %v", err)
	}
	defer stream2.Close()
	accErr := make(chan error, 1)
	go func() {
		conn, err := stream2.Accept()
		if err != nil {
			accErr <- err
			return
		}
		// TLS 1.3 下客户端证书验证错误在 Accept 之后、首次读写时才浮现；读一次把错误逼出来。
		buf := make([]byte, 5)
		_, err = conn.Read(buf)
		_ = conn.Close()
		accErr <- err
	}()
	// 客户端信任服务端 CA 且出示客户端证书，但服务端不信任客户端 CA。服务端会在
	// Accept 处拒绝；客户端侧则表现为握手被中断/超时（本侧不断言，只看服务端拒绝）。
	go func() {
		conn, err := dialManual(stream2.Addr().String(), host, validClient(), 2*time.Second)
		if err == nil && conn != nil {
			_ = conn.Close()
		}
	}()
	select {
	case err := <-accErr:
		if err == nil {
			t.Fatal("server must reject client whose cert is not in ClientCAs")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server never returned handshake error for untrusted client cert")
	}
}

// TestConsensusNewProductionBackendWithTLS 走「生产路径」：不注入 TestBackend，
// 让 consensus.New 自己用 DataDir + bbolt + TLS stream layer 建底层（覆盖
// resolveBackend 的 TLS 分支，而非测试注入的内存 transport）。单节点集群应成为
// leader，且其监听端口必须真的说 TLS——用一个 mTLS 客户端完成握手来证明
// （否则 transport 退化成明文时本测试会失败）。
func TestConsensusNewProductionBackendWithTLS(t *testing.T) {
	const host = "127.0.0.1"
	ca := newTestCA(t)
	caPool := ca.pool
	cfg := &tls.Config{
		Certificates: []tls.Certificate{ca.issueLeaf(t, host, 1)},
		RootCAs:      caPool,
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}

	// 先占一个空闲端口再释放，让 node 用它监听——这样测试能拿确切地址去握手。
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	c, err := New(Options{
		NodeID:    "prod-tls-node",
		Addr:      addr,
		DataDir:   t.TempDir(),
		Bootstrap: true,
		TLS:       cfg,
		// 时间参数放宽，容忍 CI/竞态调度放大；单节点立即成为 leader。
		HeartbeatTimeout:   500 * time.Millisecond,
		ElectionTimeout:    500 * time.Millisecond,
		LeaderLeaseTimeout: 500 * time.Millisecond,
	}, newRecordingApplier())
	if err != nil {
		t.Fatalf("New with TLS production backend: %v", err)
	}
	t.Cleanup(func() { _ = c.Shutdown() })
	if !waitCond(10*time.Second, c.IsLeader) {
		t.Fatal("single-node TLS cluster never became leader")
	}

	// 关键断言：监听端口真的说 TLS（带合法客户端证书的握手能成功）。若
	// resolveBackend 忽略 opts.TLS 退回明文 TCP，这里会握手失败。
	clientCfg := &tls.Config{
		Certificates: []tls.Certificate{ca.issueLeaf(t, host, 2)},
		RootCAs:      caPool,
		MinVersion:   tls.VersionTLS12,
	}
	conn, err := dialManual(addr, host, clientCfg, 3*time.Second)
	if err != nil {
		t.Fatalf("node port is not serving TLS (transport may have fallen back to plaintext): %v", err)
	}
	_ = conn.Close()
}

// TestClusterTransportTLS 用真实 TCP + mTLS 拉起三节点集群：种子引导成 leader，
// 其余节点经 AddServer 加入，最终一条控制面命令复制到全部副本并 apply。
//
// 这是「raft transport 已 TLS 化」的端到端证据——不是单元测试 mock，而是让三个
// 真实节点用 TLS 完成选主 + 日志复制。若 transport 退明文或握手有缺陷，这里会
// 卡在选不出 leader / 命令复制不到副本。
func TestClusterTransportTLS(t *testing.T) {
	const n = 3
	const host = "127.0.0.1"
	ca := newTestCA(t)
	caPool := ca.pool

	// 为每节点生成一张同 CA 签发的叶子证书并建 mTLS 配置（RootCAs+ClientCAs=CA 池，
	// 要求客户端证书，两个 EKU 齐全）。
	nodeCfgs := make([]*tls.Config, n)
	for i := 0; i < n; i++ {
		nodeCfgs[i] = &tls.Config{
			Certificates: []tls.Certificate{ca.issueLeaf(t, host, int64(i+1))},
			RootCAs:      caPool,
			ClientCAs:    caPool,
			ClientAuth:   tls.RequireAndVerifyClientCert,
			MinVersion:   tls.VersionTLS12,
		}
	}

	ids := make([]string, n)
	apps := make([]*recordingApplier, n)
	nodes := make([]*raftConsensus, n)
	addrs := make([]string, n)

	// 先建各节点各自的 TLS listener，拿到实际监听地址（内核分配端口），再据此
	// 配置 raft 的 advertise 地址。
	for i := 0; i < n; i++ {
		ids[i] = fmt.Sprintf("tls-node-%d", i)
		apps[i] = newRecordingApplier()
		stream, err := newTLSStreamLayer("127.0.0.1:0", nodeCfgs[i])
		if err != nil {
			t.Fatalf("listener %d: %v", i, err)
		}
		addrs[i] = stream.Addr().String()
		nt := raft.NewNetworkTransportWithConfig(&raft.NetworkTransportConfig{
			Stream:  stream,
			MaxPool: 2,
			Timeout: 10 * time.Second,
		})
		store := raft.NewInmemStore()
		snap := raft.NewInmemSnapshotStore()
		backend := &raftBackend{logs: store, stable: store, snaps: snap, trans: nt}

		opts := Options{
			NodeID:             ids[i],
			Addr:               addrs[i],
			TestBackend:        backend,
			CommitTimeout:      3 * time.Second,
			HeartbeatTimeout:   200 * time.Millisecond,
			ElectionTimeout:    200 * time.Millisecond,
			LeaderLeaseTimeout: 200 * time.Millisecond,
			TLS:                nodeCfgs[i],
		}
		if i == 0 {
			opts.Peers = []Server{{ID: ids[0], Addr: addrs[0]}}
			opts.Bootstrap = true
		}
		c, err := newRaftConsensus(opts, apps[i])
		if err != nil {
			t.Fatalf("newRaftConsensus(%s): %v", ids[i], err)
		}
		nodes[i] = c
	}
	// 收尾统一关停。
	t.Cleanup(func() {
		for _, c := range nodes {
			if c != nil {
				_ = c.Shutdown()
			}
		}
	})

	seed := nodes[0]
	if !waitCond(10*time.Second, seed.IsLeader) {
		t.Fatal("seed never became leader over TLS transport")
	}
	for i := 1; i < n; i++ {
		if err := seed.AddServer(context.Background(), ids[i], addrs[i], 0); err != nil {
			t.Fatalf("AddServer(%s): %v", ids[i], err)
		}
	}
	// 等集群稳定（leader 仍是种子）。
	if !waitCond(10*time.Second, func() bool {
		return seed.IsLeader() && seed.LeaderID() == ids[0]
	}) {
		t.Fatalf("cluster did not stabilize; leader=%q", seed.LeaderID())
	}

	// 提一条命令：必须复制到多数派并 apply。recordingApplier 会记录所有 apply。
	if _, err := seed.Propose(context.Background(), Command{Kind: KindCommand, Payload: []byte("tls-transport-check")}); err != nil {
		t.Fatalf("propose over TLS transport: %v", err)
	}
	if !waitCond(5*time.Second, func() bool {
		for _, a := range apps {
			if len(a.Applied()) == 0 {
				return false
			}
		}
		return true
	}) {
		t.Fatal("command was not applied on every node over TLS transport")
	}
}
