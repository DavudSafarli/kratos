// Copyright © 2023 Ory Corp
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"context"
	"sync"
	"time"

	"github.com/gofrs/uuid"
)

type SessionLocationPersisterProvider interface {
	SessionLocationPersister() SessionLocationPersister
}

type LocationEntry struct {
	IdentityID uuid.UUID

	Timestamp time.Time
	Latitude  float64
	Longitude float64
	Country   string
	City      string
}

type SessionLocationPersister interface {
	// CreateLocation saves a login location for an identity
	CreateLocation(ctx context.Context, entry LocationEntry, ttl time.Duration) error

	// ListLocationsByIdentity retrieves recent login locations within a time window
	ListLocationsByIdentity(ctx context.Context, identityID uuid.UUID, since time.Duration) ([]LocationEntry, error)
}

type InMemoryLocationPersister struct {
	mu    sync.Mutex
	store map[uuid.UUID][]LocationEntry
}

func NewInMemoryLocationPersister() *InMemoryLocationPersister {
	// todo: add prune logic;
	// We'll need distributed in-memory storage(redis/memcached),
	// once we have that, _inmem can be removed
	return &InMemoryLocationPersister{
		store: make(map[uuid.UUID][]LocationEntry),
	}
}

func (p *InMemoryLocationPersister) CreateLocation(ctx context.Context, entry LocationEntry, ttl time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	identityID := entry.IdentityID

	entry.IdentityID = identityID
	entry.Timestamp = time.Now()
	p.store[identityID] = append(p.store[identityID], entry)

	return nil
}

func (p *InMemoryLocationPersister) ListLocationsByIdentity(ctx context.Context, identityID uuid.UUID, since time.Duration) ([]LocationEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	entries := p.store[identityID]

	// filter by since duration
	var result []LocationEntry
	for _, e := range entries {
		if now.Sub(e.Timestamp) <= since {
			result = append(result, e)
		}
	}
	return result, nil
}
