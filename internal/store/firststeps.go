// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "context"

// settingFirstSteps is "done" once the administrator is through with the
// first steps of a new server (D200), or has left them.
const settingFirstSteps = "first_steps"

// FirstSteps reports whether the server is new, so that its administrator
// is shown the first steps.
func (s *Store) FirstSteps(ctx context.Context) (bool, error) {
	v, _, err := s.setting(ctx, settingFirstSteps)
	return err == nil && v != "done", err
}

// EndFirstSteps keeps that the administrator is through with the first
// steps.
func (s *Store) EndFirstSteps(ctx context.Context) error {
	return s.setSetting(ctx, settingFirstSteps, "done")
}
