package nats

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
)

type jetStreamMsgPublisher interface {
	PublishMsg(ctx context.Context, msg *nats.Msg, opts ...jetstream.PublishOpt) (*jetstream.PubAck, error)
}

type Publisher struct {
	js jetStreamMsgPublisher
}

func NewPublisher(ctx context.Context, nc *nats.Conn) (*Publisher, error) {
	return NewPublisherWithStream(ctx, nc, StreamName)
}

func NewPublisherWithStream(ctx context.Context, nc *nats.Conn, streamName string) (*Publisher, error) {
	streamName = strings.TrimSpace(streamName)
	if streamName == "" {
		streamName = StreamName
	}

	js, err := jetstream.New(nc)
	if err != nil {
		return nil, fmt.Errorf("create jetstream context: %w", err)
	}

	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     streamName,
		Subjects: []string{"forge.identity.v1.>"},
		Storage:  jetstream.FileStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("ensure jetstream stream %s: %w", streamName, err)
	}

	return &Publisher{js: js}, nil
}

func (p *Publisher) PublishIdentityCreated(ctx context.Context, event domain.IdentityCreatedEvent) error {
	enc, err := EncodeIdentityCreated(event)
	if err != nil {
		return err
	}
	return p.PublishRaw(ctx, enc.Subject, enc.EventID, enc.CorrelationID, enc.Payload)
}

func (p *Publisher) PublishIdentityRolesUpdated(ctx context.Context, event domain.IdentityRolesUpdatedEvent) error {
	enc, err := EncodeIdentityRolesUpdated(event)
	if err != nil {
		return err
	}
	return p.PublishRaw(ctx, enc.Subject, enc.EventID, enc.CorrelationID, enc.Payload)
}

func (p *Publisher) PublishIdentityDeactivated(ctx context.Context, event domain.IdentityDeactivatedEvent) error {
	enc, err := EncodeIdentityDeactivated(event)
	if err != nil {
		return err
	}
	return p.PublishRaw(ctx, enc.Subject, enc.EventID, enc.CorrelationID, enc.Payload)
}

func (p *Publisher) PublishRaw(ctx context.Context, subject string, eventID uuid.UUID, correlationID string, payload []byte) error {
	natsMsg := nats.NewMsg(subject)
	natsMsg.Data = payload
	natsMsg.Header.Set("Nats-Msg-Id", eventID.String())
	natsMsg.Header.Set("X-Event-Type", subject)
	if correlationID != "" {
		natsMsg.Header.Set("X-Correlation-Id", correlationID)
	}
	observability.InjectTraceHeaders(ctx, func(key, value string) {
		natsMsg.Header.Set(key, value)
	})

	if _, err := p.js.PublishMsg(ctx, natsMsg); err != nil {
		return fmt.Errorf("publish jetstream %s: %w", subject, err)
	}
	return nil
}
