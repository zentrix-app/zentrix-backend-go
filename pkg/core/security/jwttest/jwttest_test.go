package jwttest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPair(t *testing.T) {
	pair := NewPair(t)
	require.NotNil(t, pair)
	assert.NotNil(t, pair.Signer)
	assert.NotNil(t, pair.Verifier)
	assert.NotEmpty(t, pair.PublicKeyPEM)

	adminTok := pair.AdminToken(t)
	assert.NotEmpty(t, adminTok)

	adminCaller, err := pair.Verifier.ExtractCaller(adminTok)
	require.NoError(t, err)
	assert.True(t, adminCaller.IsAdmin)
	assert.Equal(t, "adm-test", adminCaller.AdminID)
	assert.Equal(t, "OPERATOR", adminCaller.AdminRole)

	userTok := pair.UserToken(t)
	assert.NotEmpty(t, userTok)

	userCaller, err := pair.Verifier.ExtractCaller(userTok)
	require.NoError(t, err)
	assert.False(t, userCaller.IsAdmin)
	assert.Equal(t, "F2", userCaller.TenantRole)
	assert.Equal(t, uint(1), userCaller.UserID)
}
