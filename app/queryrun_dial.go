package main

// Query Runner and Benchmark — how a node or a Kubernetes Service is dialled, and the
// small numeric helpers both tools share.

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

// dialNodeDSN resolves the node's address on its own engine and builds a native driver
// DSN dialing it directly — Docker's embedded DNS doesn't know the Intranet's *.<domain>
// names; stackDial (nodedial.go) reaches a Docker node's bridge IP or a VM node's host-only IP.
// Shared by the Query Runner and Benchmark.
// An empty database means the engine default (MySQL: none; Postgres: "postgres").
func (a *App) dialNodeDSN(ctx context.Context, stackID int64, containerID, engine, user, pass, database string) (string, string, error) {
	// Port 0 → the engine's default, i.e. every classic node.
	return a.dialNodeDSNPort(ctx, stackID, containerID, engine, user, pass, database, 0)
}

// dialNodeDSNPort is dialNodeDSN with an explicit port. An All-in-One instance
// never listens on its product's default, so its port must be carried here
// rather than inferred from the engine.
func (a *App) dialNodeDSNPort(ctx context.Context, stackID int64, containerID, engine, user, pass, database string, port int) (string, string, error) {
	netName := networkName(stackID)
	eng := a.dialEngine(stackID, containerID)
	ip, err := eng.ContainerIP(ctx, containerID, netName)
	if err != nil || ip == "" {
		return "", "", fmt.Errorf("could not resolve node address on the stack network")
	}
	if engine == "mysql" {
		p := port
		if p == 0 {
			p = 3306
		}
		return "mysql", qrMySQLDSN(user, pass, fmt.Sprintf("%s:%d", ip, p), database), nil
	}
	if port == 0 {
		port = 5432
	}
	db := database
	if db == "" {
		db = "postgres"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     fmt.Sprintf("%s:%d", ip, port),
		Path:     "/" + db,
		RawQuery: "sslmode=prefer&connect_timeout=10",
	}).String()
	return "pgx", dsn, nil
}

// dialAddrDSN builds a driver DSN for a target whose address is already known — a
// Kubernetes Service, where there is no container of DBCanvas's to inspect because the
// database is a pod behind a LoadBalancer or a NodePort.
//
// A MetalLB address is carved out of the stack's own subnet and a NodePort is on a k3s node
// container, so both are reached the same way as a node's own address (stackDial).
func (a *App) dialAddrDSN(ctx context.Context, stackID int64, engine, user, pass, database, addr string, port int, sslmode string) (string, string, error) {
	hostPort := fmt.Sprintf("%s:%d", addr, port)
	if engine == "mysql" {
		return "mysql", qrMySQLDSN(user, pass, hostPort, database), nil
	}
	db := database
	if db == "" {
		db = "postgres"
	}
	if sslmode == "" {
		// A PostgreSQL operator terminates TLS on every Service and refuses a
		// plaintext client outright, so `prefer` would fail where `require` works.
		sslmode = "prefer"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     hostPort,
		Path:     "/" + db,
		RawQuery: "sslmode=" + sslmode + "&connect_timeout=10",
	}).String()
	return "pgx", dsn, nil
}

func percentile(sample []float64, p float64) float64 {
	if len(sample) == 0 {
		return 0
	}
	s := append([]float64(nil), sample...)
	sort.Float64s(s)
	idx := int(p * float64(len(s)-1))
	return s[idx]
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// qrMySQLDSN builds a go-sql-driver DSN (Config handles credential escaping).
func qrMySQLDSN(user, pass, addr, db string) string {
	c := mysql.NewConfig()
	c.User = user
	c.Passwd = pass
	c.Net = "tcp"
	c.Addr = addr
	c.DBName = db
	c.Timeout = 10 * time.Second
	c.Params = map[string]string{"parseTime": "true"}
	c.AllowNativePasswords = true
	return c.FormatDSN()
}

// qrLatSample is the Benchmark's latency reservoir size.
const qrLatSample = 5000
