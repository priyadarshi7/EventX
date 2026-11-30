package outbox

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/priyadarshi7/eventx/libs/kafkax"
)

// KafkaPublisher sends batches with franz-go. Idempotent producing and acks=all mean a
// broker retry never duplicates or loses a record inside one producer session.
type KafkaPublisher struct{ cl *kgo.Client }

func NewKafka(brokers string) (*KafkaPublisher, error) {
	auth, err := kafkax.AuthOptions() // booking's own Kafka principal (KAFKA_SASL_*, KAFKA_TLS)
	if err != nil {
		return nil, fmt.Errorf("kafka security: %w", err)
	}
	opts := append(auth,
		kgo.SeedBrokers(strings.Split(brokers, ",")...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProduceRequestTimeout(10*time.Second),
		kgo.RecordDeliveryTimeout(15*time.Second),
		kgo.AllowAutoTopicCreation(), // dev convenience; production creates topics explicitly
	)
	cl, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("kafka client: %w", err)
	}
	return &KafkaPublisher{cl: cl}, nil
}

func (k *KafkaPublisher) Publish(ctx context.Context, msgs []Message) error {
	recs := make([]*kgo.Record, len(msgs))
	for i, m := range msgs {
		recs[i] = &kgo.Record{
			Topic: m.Topic, Key: []byte(m.Key), Value: m.Value,
			Headers: []kgo.RecordHeader{
				{Key: "event_id", Value: []byte(m.ID.String())},
				{Key: "type", Value: []byte(m.Type)},
				{Key: "request_id", Value: []byte(m.RequestID)},
			},
		}
	}
	return k.cl.ProduceSync(ctx, recs...).FirstErr()
}

func (k *KafkaPublisher) Close() { k.cl.Close() }
