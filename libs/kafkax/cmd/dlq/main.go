// Command dlq is the operator's tool for dead-letter topics.
//
//	go run ./cmd/dlq -group notification                         list what is pending
//	go run ./cmd/dlq -group notification -action replay -limit 5  after fixing the cause
//	go run ./cmd/dlq -group notification -action discard -limit 1 give up on a record (explicit limit)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/user"
	"time"

	"github.com/priyadarshi7/eventx/libs/kafkax"
)

func main() {
	brokers := flag.String("brokers", envOr("KAFKA_BROKERS", "localhost:9092"), "Kafka brokers")
	topic := flag.String("topic", "order.events", "source topic")
	group := flag.String("group", "", "consumer group whose dead letters to work on (e.g. notification)")
	action := flag.String("action", "list", "list | replay | discard")
	limit := flag.Int("limit", 0, "how many records (list defaults to 20; replay and discard require it)")
	flag.Parse()

	if *group == "" {
		fail("-group is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	switch *action {
	case "list":
		if *limit <= 0 {
			*limit = 20
		}
		items, err := kafkax.List(ctx, *brokers, *topic, *group, *limit)
		check(err)
		if len(items) == 0 {
			fmt.Println("no pending dead letters")
			return
		}
		for _, d := range items {
			var ev struct {
				Type string `json:"type"`
				Data struct {
					OrderID string `json:"order_id"`
				} `json:"data"`
			}
			_ = json.Unmarshal(d.Value, &ev) // a poison record has no type: that is fine
			fmt.Printf("p%d@%d  %s  reason=%s attempts=%s replays=%s\n    type=%q order=%q\n    error: %s\n",
				d.Partition, d.Offset, d.Headers[kafkax.HeaderFailedAt], d.Headers[kafkax.HeaderReason],
				d.Headers[kafkax.HeaderAttempts], orZero(d.Headers[kafkax.HeaderReplays]), ev.Type, ev.Data.OrderID, d.Headers[kafkax.HeaderError])
		}
	case "replay", "discard":
		if *limit <= 0 {
			fail("-limit is required for " + *action + " (look with -action list first)")
		}
		run := kafkax.Replay
		if *action == "discard" {
			run = kafkax.Discard
		}
		who := operator()
		n, err := run(ctx, kafkax.Action{Brokers: *brokers, Topic: *topic, Group: *group, Limit: *limit, Operator: who})
		fmt.Printf("%s: %d record(s) by %s (recorded in %s)\n", *action, n, who, kafkax.AuditTopic)
		check(err)
	default:
		fail("unknown -action " + *action)
	}
}

// operator names who is acting, for the audit trail: the authenticated Kafka principal when there is
// one (the broker vouches for it), plus the machine account that ran the command.
func operator() string {
	name := "unknown"
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if principal := os.Getenv("KAFKA_SASL_USERNAME"); principal != "" {
		return principal + " (" + name + ")"
	}
	return name
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func check(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "dlq: "+msg)
	os.Exit(1)
}
