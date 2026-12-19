// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package grpc

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	handedTokenLife    = time.Hour // GitHub ends them by then
	cancelTokenTimeout = 10 * time.Second
)

type tokenCanceller interface {
	CancelAppToken(ctx context.Context, token string) error
}

// handedTokens remembers which tokens a workflow holds, to end them with it
// (#476). Only in memory: after a restart the tokens run out by themselves.
type handedTokens struct {
	mu         sync.Mutex
	byWorkflow map[string]*handed
}

type handed struct {
	at     time.Time
	forge  tokenCanceller
	tokens []string
}

func (h *handedTokens) add(workflow string, forge tokenCanceller, token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, old := range h.byWorkflow {
		if time.Since(old.at) > handedTokenLife {
			delete(h.byWorkflow, id)
		}
	}
	if h.byWorkflow == nil {
		h.byWorkflow = map[string]*handed{}
	}
	if h.byWorkflow[workflow] == nil {
		h.byWorkflow[workflow] = &handed{at: time.Now(), forge: forge}
	}
	h.byWorkflow[workflow].tokens = append(h.byWorkflow[workflow].tokens, token)
}

// cancel ends the workflow's tokens without making anybody wait for it.
func (h *handedTokens) cancel(workflow string) {
	h.mu.Lock()
	held := h.byWorkflow[workflow]
	delete(h.byWorkflow, workflow)
	h.mu.Unlock()
	if held == nil {
		return
	}
	go func() {
		for _, token := range held.tokens {
			ctx, done := context.WithTimeout(context.Background(), cancelTokenTimeout)
			if err := held.forge.CancelAppToken(ctx, token); err != nil {
				log.Warn().Err(err).Str("workflow_id", workflow).Msg("job tokens: cannot cancel one; it runs out within the hour")
			}
			done()
		}
	}()
}
