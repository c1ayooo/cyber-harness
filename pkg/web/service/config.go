package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/core/extension"
	types "github.com/chainreactors/cyber/core/types"
	cfg "github.com/chainreactors/cyber/pkg/config"
	profile "github.com/chainreactors/cyber/pkg/profile"
	managementapi "github.com/chainreactors/cyber/pkg/web/api"
	"google.golang.org/protobuf/proto"
)

type ConfigStore interface {
	GetDistributeConfig(context.Context) (string, bool, *types.DistributeConfig, error)
	PrepareDistributeConfig(context.Context, *types.DistributeConfig) (*PreparedConfig, error)
	CommitDistributeConfig(context.Context, *PreparedConfig) error
	DiscardDistributeConfig(*PreparedConfig)
}

type PreparedConfig struct {
	Config      *types.DistributeConfig
	Runtime     *cfg.Option
	RuntimePath string
	TargetPath  string
}

// GetDistributeConfig exposes stored configuration without transferring ownership.
func (s *Service) GetDistributeConfig(ctx context.Context) (string, bool, *types.DistributeConfig, error) {
	if s.configStore == nil {
		return "", false, nil, managementapi.Errorf(managementapi.CodeFailedPrecondition, "config store is not configured")
	}
	return s.configStore.GetDistributeConfig(ctx)
}

func (s *Service) SaveConfig(ctx context.Context, config *types.DistributeConfig) (*types.ConfigView, error) {
	select {
	case s.configGate <- struct{}{}:
		defer func() { <-s.configGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.saveConfig(ctx, config)
}

// closePending runs under configGate. A failed drain keeps the candidate owned.
func (s *Service) closePending(ctx context.Context) error {
	if s.pending == nil {
		return nil
	}
	err := s.pending.Close(ctx)
	if !errors.Is(err, extension.ErrCloseIncomplete) {
		s.pending = nil
	}
	return err
}

func (s *Service) saveConfig(ctx context.Context, config *types.DistributeConfig) (view *types.ConfigView, resultErr error) {
	if s.configStore == nil {
		return nil, managementapi.Errorf(managementapi.CodeFailedPrecondition, "config store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closing {
		return nil, managementapi.Errorf(managementapi.CodeFailedPrecondition, "config service is closed")
	}
	if err := s.closePending(ctx); err != nil {
		return nil, fmt.Errorf("close previous config candidate: %w", err)
	}
	if err := managementapi.ValidateLLMConfig(config.GetLlm()); err != nil {
		return nil, managementapi.NewError(managementapi.CodeInvalidArgument, err)
	}
	_, _, current, err := s.configStore.GetDistributeConfig(ctx)
	if err != nil {
		return nil, err
	}
	prepared, err := s.configStore.PrepareDistributeConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			s.configStore.DiscardDistributeConfig(prepared)
		}
	}()
	if prepared == nil || prepared.Config == nil {
		return nil, fmt.Errorf("config store returned no prepared config")
	}
	if err := managementapi.ValidateLLMConfig(prepared.Config.GetLlm()); err != nil {
		return nil, managementapi.NewError(managementapi.CodeInvalidArgument, err)
	}
	if proto.Equal(current, prepared.Config) {
		return s.api.Config.View(ctx)
	}
	// Provider edits belong to the existing owner. Building an installation
	// graph here would cancel local sessions and drop their model context.
	previousGraph, nextGraph := proto.CloneOf(current), proto.CloneOf(prepared.Config)
	if previousGraph != nil && nextGraph != nil {
		previousGraph.Llm, nextGraph.Llm = nil, nil
		if proto.Equal(previousGraph, nextGraph) {
			s.appMu.Lock()
			target, supported := s.profile.(interface {
				CommitProvider(context.Context, provider.ProviderConfig, func() error) error
			})
			s.appMu.Unlock()
			providerConfig := cfg.ProviderConfigFromProto(prepared.Config.GetLlm())
			// Incomplete provider drafts still use the existing save path, whose
			// optional startup permits an unconfigured provider. A hot update
			// requires a client that can be validated before publication.
			if supported && strings.TrimSpace(providerConfig.APIKey) != "" {
				commit := func() error {
					if err := s.configStore.CommitDistributeConfig(ctx, prepared); err != nil {
						return err
					}
					committed = true
					return nil
				}
				if err := target.CommitProvider(ctx, providerConfig, commit); err != nil {
					return nil, managementapi.NewError(managementapi.CodeFailedPrecondition, fmt.Errorf("update provider: %w", err))
				}
				if s.agents != nil {
					s.agents.BroadcastConfigReload(s.configWithRuntimeLLM(prepared.Config))
				}
				return s.api.Config.View(ctx)
			}
		}
	}
	// A rule library revision belongs to the scan nodes: they reload their
	// rule engines when the broadcast reaches them. Nothing changes in this
	// Hub process, so the config is committed and published without building
	// a candidate profile, which would cancel local sessions. 4z
	if _, only := cfg.RulesRevisionChange(current, prepared.Config); only {
		if err := s.configStore.CommitDistributeConfig(ctx, prepared); err != nil {
			return nil, err
		}
		committed = true
		if s.agents != nil {
			s.agents.BroadcastConfigReload(s.configWithRuntimeLLM(prepared.Config))
		}
		return s.api.Config.View(ctx)
	}
	if mode, onlyMode := cfg.GuardrailModeChange(current, prepared.Config); onlyMode {
		s.appMu.Lock()
		target, supported := s.profile.(interface{ SetGuardrailMode(string) error })
		s.appMu.Unlock()
		if supported {
			if err := target.SetGuardrailMode(mode); err != nil {
				return nil, fmt.Errorf("apply guardrail mode: %w", err)
			}
			if err := s.configStore.CommitDistributeConfig(ctx, prepared); err != nil {
				previousMode, _ := cfg.GuardrailModeChange(prepared.Config, current)
				return nil, errors.Join(err, target.SetGuardrailMode(previousMode))
			}
			committed = true
			if s.agents != nil {
				s.agents.BroadcastConfigReload(s.configWithRuntimeLLM(prepared.Config))
			}
			return s.api.Config.View(ctx)
		}
	}
	// Candidate cleanup has its own budget: the request may already be canceled.
	// An unfinished candidate remains owned here for Close or the next Save.
	defer func() {
		if s.pending != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			resultErr = errors.Join(resultErr, s.closePending(cleanupCtx))
		}
	}()
	var next profile.Profile
	if s.buildProfile != nil {
		next, err = s.buildProfile(ctx, prepared)
		if next != nil {
			s.appMu.Lock()
			owned := next == s.profile
			s.appMu.Unlock()
			if owned {
				return nil, errors.Join(err, fmt.Errorf("profile builder returned an already owned profile"))
			}
		}
		if next != nil {
			s.pending = next
		}
		if err != nil {
			return nil, managementapi.NewError(managementapi.CodeFailedPrecondition, fmt.Errorf("reload cyber runtime: %w", err))
		}
		if next == nil {
			return nil, fmt.Errorf("reload cyber runtime returned no app")
		}
		if !next.Active() {
			return nil, fmt.Errorf("config candidate is not ready: profile is not active")
		}
	}
	commit := func() error {
		if err := s.configStore.CommitDistributeConfig(ctx, prepared); err != nil {
			return err
		}
		committed = true
		return nil
	}
	if next != nil {
		if err := s.swapProfile(next, commit); err != nil {
			return nil, err
		}
		s.pending = nil
	} else if err := commit(); err != nil {
		return nil, err
	}
	if s.agents != nil {
		s.agents.BroadcastConfigReload(s.configWithRuntimeLLM(prepared.Config))
	}
	return s.api.Config.View(ctx)
}

func (s *Service) ActivateConfig(ctx context.Context, id string) (*types.ConfigView, error) {
	select {
	case s.configGate <- struct{}{}:
		defer func() { <-s.configGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, managementapi.Errorf(managementapi.CodeInvalidArgument, "LLM profile id is required")
	}
	_, _, stored, err := s.GetDistributeConfig(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, profile := range stored.GetLlm().GetProviders() {
		if profile.GetId() == id {
			found = true
			break
		}
	}
	if !found {
		return nil, managementapi.Errorf(managementapi.CodeNotFound, "LLM profile %q was not found", id)
	}
	next := proto.CloneOf(stored)
	if next.Llm == nil {
		next.Llm = &types.LLMConfig{}
	}
	next.Llm.ActiveProfile = id
	return s.saveConfig(ctx, next)
}
