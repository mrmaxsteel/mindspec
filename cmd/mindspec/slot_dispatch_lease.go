package main

import (
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

// slotDispatchLease binds a kernel slot launch to its current lease generation.
func slotDispatchLease(root string, reg panel.Registration, slot string) (string, int, func(func() error) error, error) {
	direct := func(fn func() error) error { return fn() }
	if reg.Panel.KernelGate == "" {
		return "", 0, direct, nil
	}
	state, err := panelKernelStateFn(root, reg.Panel.Spec)
	if err != nil {
		return "", 0, direct, err
	}
	if state == nil {
		return "", 0, direct, checkoutFailure("slot has no kernel state", "run mindspec next-action --spec "+shellQuoteTarget(reg.Panel.Spec))
	}
	step, err := kernelSlotStep(*state, reg.Panel, slot)
	if err != nil {
		return "", 0, direct, err
	}
	lease, err := kernel.SlotLease(*state, step)
	if err != nil {
		return "", 0, direct, err
	}
	locked := func(fn func() error) error {
		return phase.WithPhaseLock(state.Root, func() error {
			if err := state.Store.CheckUnchanged(step); err != nil {
				return err
			}
			if _, err := kernel.SlotLease(*state, step); err != nil {
				return err
			}
			return fn()
		})
	}
	return step, lease.Generation, locked, nil
}
