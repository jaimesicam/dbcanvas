package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dexWireMongo speaks enough of the wire protocol for the driver, so that the commands the Explorer
// sends can be checked without a server. answer gets each command and returns its reply.
type dexWireMongo struct {
	mu     sync.Mutex
	set    string // the replica set's name; "" is a standalone
	answer func(cmd bson.D) bson.D
	seen   []bson.D
}

func (f *dexWireMongo) names() (out []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.seen {
		out = append(out, c[0].Key)
	}
	return out
}

func (f *dexWireMongo) reply(cmd bson.D) bson.D {
	switch cmd[0].Key {
	case "hello", "isMaster", "ismaster":
		r := bson.D{{Key: "ok", Value: 1}, {Key: "isWritablePrimary", Value: true}, {Key: "ismaster", Value: true}, {Key: "helloOk", Value: true},
			{Key: "minWireVersion", Value: 0}, {Key: "maxWireVersion", Value: 25}, {Key: "maxBsonObjectSize", Value: 16777216},
			{Key: "maxMessageSizeBytes", Value: 48000000}, {Key: "maxWriteBatchSize", Value: 100000}, {Key: "logicalSessionTimeoutMinutes", Value: 30}}
		if f.set != "" {
			r = append(r, bson.E{Key: "setName", Value: f.set}, bson.E{Key: "hosts", Value: bson.A{"fake:27017"}}, bson.E{Key: "primary", Value: "fake:27017"}, bson.E{Key: "me", Value: "fake:27017"})
		}
		return r
	case "ping", "endSessions":
		return bson.D{{Key: "ok", Value: 1}}
	}
	f.mu.Lock()
	f.seen = append(f.seen, cmd)
	f.mu.Unlock()
	if r := f.answer(cmd); r != nil {
		return append(r, bson.E{Key: "ok", Value: 1})
	}
	return bson.D{{Key: "ok", Value: 1}}
}

func (f *dexWireMongo) serve(c net.Conn) {
	defer c.Close()
	for {
		var h [16]byte
		if _, err := io.ReadFull(c, h[:]); err != nil {
			return
		}
		b := make([]byte, binary.LittleEndian.Uint32(h[:])-16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		var cmd bson.D
		op := binary.LittleEndian.Uint32(h[12:])
		out := []byte{}
		if op == 2004 { // OP_QUERY, the first hello
			i := 4
			for b[i] != 0 {
				i++
			}
			_ = bson.Unmarshal(b[i+9:], &cmd)
			doc, _ := bson.Marshal(f.reply(cmd))
			out = append(make([]byte, 20), doc...)
			binary.LittleEndian.PutUint32(out[16:], 1) // one document
			op = 1
		} else {
			for p := b[4:]; len(p) > 0; {
				kind := p[0]
				p = p[1:]
				n := binary.LittleEndian.Uint32(p)
				if kind == 0 {
					_ = bson.Unmarshal(p[:n], &cmd)
				} else {
					i := 4
					for p[i] != 0 {
						i++
					}
					list := bson.A{}
					for q := p[i+1 : n]; len(q) > 0; {
						k := binary.LittleEndian.Uint32(q)
						var d bson.D
						_ = bson.Unmarshal(q[:k], &d)
						list = append(list, d)
						q = q[k:]
					}
					cmd = append(cmd, bson.E{Key: string(p[4:i]), Value: list})
				}
				p = p[n:]
			}
			doc, _ := bson.Marshal(f.reply(cmd))
			out = append(make([]byte, 5), doc...)
		}
		var rh [16]byte
		binary.LittleEndian.PutUint32(rh[:], uint32(16+len(out)))
		copy(rh[8:12], h[:4])
		binary.LittleEndian.PutUint32(rh[12:], op)
		if _, err := c.Write(append(rh[:], out...)); err != nil {
			return
		}
	}
}

func dexWireMongoSession(t *testing.T, f *dexWireMongo) (*App, *dexSession) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { l.Close() })
	old := dexOpenStub
	dexOpenStub = func(ctx context.Context, tg dexTarget) (dexAdapter, error) {
		c, err := mongo.Connect(ctx, options.Client().ApplyURI("mongodb://"+l.Addr().String()+"/?directConnection=true"))
		if err != nil {
			return nil, err
		}
		return &dexMongoAdapter{client: c, closer: func() { _ = c.Disconnect(context.Background()) }, caps: dexCapsFor(dexMongoDB, false)}, nil
	}
	t.Cleanup(func() { dexOpenStub = old })
	a := newTestApp(t)
	s, err := a.dexSessionOpen(context.Background(), dexTarget{Conn: dexConnection{ID: "1~n~m", Engine: dexMongoDB, Transport: "network", Kind: "mongodb"}}, "shop", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.end("the test ended") })
	return a, s
}
