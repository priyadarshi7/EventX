// Command stub stands in for the world around booking during a load test, so the test can never
// touch real data:
//
//   - it makes a THROWAWAY signing key, writes its public half for booking to verify with, and
//     writes one access token per pretend customer (the real signing seed is never read);
//   - it answers catalog's GetShow for ANY id with one synthetic hall, so every run can use a
//     fresh show without adding anything to the real catalog.
//
// It listens on this machine only.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
)

type catalog struct {
	catalogv1.UnimplementedShowServiceServer
	rows, seats int
}

func (c catalog) GetShow(_ context.Context, req *catalogv1.GetShowRequest) (*catalogv1.GetShowResponse, error) {
	layout := make([]*catalogv1.LayoutRow, 0, c.rows)
	for i := range c.rows {
		layout = append(layout, &catalogv1.LayoutRow{Row: rowName(i), Seats: int32(c.seats), Tier: "standard"})
	}
	return &catalogv1.GetShowResponse{Show: &catalogv1.Show{
		Id: req.GetId(),
		// One event per show: the waiting room caps tickets per event, and the same pretend
		// customers take part in every run.
		EventId:    uuid.NewSHA1(uuid.NameSpaceOID, []byte("loadtest-event:"+req.GetId())).String(),
		VenueName:  "Load test hall",
		ScreenName: "Main",
		StartsAt:   timestamppb.New(time.Now().Add(7 * 24 * time.Hour)),
		Layout:     layout,
		Prices:     []*catalogv1.TierPrice{{Tier: "standard", PricePaise: 25000}},
	}}, nil
}

// rowName turns 0, 1, ... 25, 26 into A, B, ... Z, AA.
func rowName(i int) string {
	if i < 26 {
		return string(rune('A' + i))
	}
	return string(rune('A'+i/26-1)) + string(rune('A'+i%26))
}

func writeCredentials(dir string, users int) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	expires := jwt.NewNumericDate(time.Now().Add(2 * time.Hour))
	token := func(role string) (string, error) {
		claims := struct {
			Role string `json:"role"`
			jwt.RegisteredClaims
		}{role, jwt.RegisteredClaims{Subject: uuid.NewString(), ExpiresAt: expires}}
		return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(priv)
	}
	tokens := make([]string, users)
	for i := range tokens {
		if tokens[i], err = token("user"); err != nil {
			return err
		}
	}
	admin, err := token("admin") // the load test switches queues on with this
	if err != nil {
		return err
	}
	raw, err := json.Marshal(tokens)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), raw, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "admin.token"), []byte(admin), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "public.key"), []byte(base64.StdEncoding.EncodeToString(pub)), 0o600)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19080", "gRPC listen address")
	out := flag.String("out", ".out", "directory for public.key and tokens.json")
	users := flag.Int("users", 2000, "how many pretend customers to make tokens for")
	rows := flag.Int("rows", 20, "rows in the hall")
	seats := flag.Int("seats", 50, "seats in each row")
	flag.Parse()

	if err := writeCredentials(*out, *users); err != nil {
		log.Fatal(err)
	}
	lis, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	srv := grpc.NewServer()
	catalogv1.RegisterShowServiceServer(srv, catalog{rows: *rows, seats: *seats})
	fmt.Printf("ready: %d tokens, a hall of %d seats, catalog on %s\n", *users, *rows**seats, *addr)
	log.Fatal(srv.Serve(lis))
}
