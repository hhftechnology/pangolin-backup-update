package controller

import (
	"net/http"
	"testing"
)

// basicInventory hides the revision-checked deletes, like an older store.
type basicInventory struct{ inventoryStore }

func TestDeleteWithoutRevisionSupport(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	host := fixtureHost()
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/hosts", host, inventoryOrigin, true), http.StatusCreated)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/domains", fixtureDomain(1), inventoryOrigin, true), http.StatusCreated)
	e.db = basicInventory{e.db}
	for _, c := range []struct {
		path   string
		status int
	}{
		{"/domains/0", http.StatusNotFound},
		{"/hosts/1", http.StatusConflict}, // a domain still points at it
		{"/domains/1", http.StatusNoContent},
		{"/domains/1", http.StatusNotFound},
		{"/hosts/1", http.StatusNoContent},
	} {
		assertStatus(t, inventoryRequest(t, h, http.MethodDelete, c.path, nil, inventoryOrigin, true), c.status)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodDelete, "/hosts/1", `{"x":1}`, inventoryOrigin, true), http.StatusBadRequest)
	assertStatus(t, inventoryRequest(t, h, http.MethodDelete, "/hosts/1", nil, "https://elsewhere.example.test", true), http.StatusForbidden)
}
