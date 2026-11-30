package kafkax

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// AuthOptions builds the connection security from the environment, the same way for every producer,
// consumer and tool:
//
//	KAFKA_SASL_USERNAME, KAFKA_SASL_PASSWORD   this process's own principal (ACLs are granted to it)
//	KAFKA_SASL_MECHANISM                       SCRAM-SHA-512 (default) | SCRAM-SHA-256 | PLAIN
//	KAFKA_TLS=true                             encrypt the connection (always in production)
//
// With nothing set the connection is plaintext and anonymous: for the local dev broker only.
func AuthOptions() ([]kgo.Opt, error) {
	var opts []kgo.Opt
	if os.Getenv("KAFKA_TLS") == "true" {
		opts = append(opts, kgo.DialTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}))
	}
	user, pass := os.Getenv("KAFKA_SASL_USERNAME"), os.Getenv("KAFKA_SASL_PASSWORD")
	switch {
	case user == "" && pass == "":
		return opts, nil
	case user == "" || pass == "":
		// Half a credential is a mistake; silently connecting anonymously would hide it.
		return nil, errors.New("set both KAFKA_SASL_USERNAME and KAFKA_SASL_PASSWORD, or neither")
	}
	switch m := os.Getenv("KAFKA_SASL_MECHANISM"); m {
	case "", "SCRAM-SHA-512":
		opts = append(opts, kgo.SASL(scram.Auth{User: user, Pass: pass}.AsSha512Mechanism()))
	case "SCRAM-SHA-256":
		opts = append(opts, kgo.SASL(scram.Auth{User: user, Pass: pass}.AsSha256Mechanism()))
	case "PLAIN":
		opts = append(opts, kgo.SASL(plain.Auth{User: user, Pass: pass}.AsMechanism()))
	default:
		return nil, fmt.Errorf("unknown KAFKA_SASL_MECHANISM %q", m)
	}
	return opts, nil
}

func newClient(brokers string, opts ...kgo.Opt) (*kgo.Client, error) {
	auth, err := AuthOptions()
	if err != nil {
		return nil, err
	}
	all := append([]kgo.Opt{kgo.SeedBrokers(strings.Split(brokers, ",")...)}, auth...)
	return kgo.NewClient(append(all, opts...)...)
}
