package undocopt_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

func TestSet(t *testing.T) {
	type client struct{ pkg func() *undocopt.Package }
	installed := undocopt.Of
	t.Cleanup(func() { undocopt.Of = installed })
	called := 0
	pkg := func() *undocopt.Package {
		called++

		return &undocopt.Package{Client: undoc.ClientAcquiring}
	}

	var c client
	undocopt.Of = nil
	undocopt.Set(&c, pkg)
	assert.Nil(t, c.pkg)

	undocopt.Of = func(c any) *func() *undocopt.Package { return &c.(*client).pkg }
	undocopt.Set(&c, pkg)
	assert.Zero(t, called)
	assert.Equal(t, undoc.ClientAcquiring, c.pkg().Client)
}
