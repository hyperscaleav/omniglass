package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// productCloudFeedBody is one cloud that feeds a product (#3562, ADR-3556): a
// cloud driver and the match key the cloud names the product's devices by.
type productCloudFeedBody struct {
	Driver   string `json:"driver" doc:"The cloud driver's name"`
	DriverID string `json:"driver_id" doc:"The cloud driver's uuid, the stable form of driver"`
	MatchKey string `json:"match_key" doc:"The property type the cloud names a device by, for example ucc-device-id"`
}

func toProductCloudFeedBody(f *storage.ProductCloudFeed) productCloudFeedBody {
	return productCloudFeedBody{Driver: f.DriverName, DriverID: f.DriverID, MatchKey: f.MatchKey}
}

type listProductCloudFeedsOutput struct {
	Body struct {
		CloudFeeds []productCloudFeedBody `json:"cloud_feeds"`
	}
}

type productCloudFeedOutput struct {
	Body productCloudFeedBody
}

type productCloudFeedPathInput struct {
	ID     string `path:"id" doc:"The product, by name or uuid" example:"boreal-edge-55"`
	Driver string `path:"driver" doc:"The cloud driver, by name or uuid"`
}

type setProductCloudFeedInput struct {
	ID     string `path:"id" doc:"The product, by name or uuid" example:"boreal-edge-55"`
	Driver string `path:"driver" doc:"The cloud driver, by name or uuid"`
	Body   struct {
		MatchKey string `json:"match_key" minLength:"1" doc:"The property type the cloud names a device of this product by, for example ucc-device-id; it must be a registered property type"`
	}
}

func mapProductCloudFeedErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrIdentityBindingKeyUnregistered):
		return huma.Error422UnprocessableEntity("match_key is not a registered property type")
	case errors.Is(err, storage.ErrProductRefNotFound):
		return huma.Error422UnprocessableEntity("unknown driver")
	}
	return mapTypeErr(err, "product cloud feed")
}

// registerProductCloudFeedRoutes wires the clouds that feed a product. Gated by
// the product permissions, like the product's contract lines.
func registerProductCloudFeedRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-product-cloud-feeds",
		Method:      http.MethodGet,
		Path:        "/products/{namespace}/{id}/cloud-feeds",
		Summary:     "List the clouds that feed a product",
		Description: "Lists the cloud drivers that feed the product beside its own driver, each with the match key the cloud names the product's devices by, ordered by driver name. Gated by product:read.",
	}, "product", "read"), func(ctx context.Context, in *productPathInput) (*listProductCloudFeedsOutput, error) {
		items, err := gw.ListProductCloudFeeds(ctx, in.ID)
		if err != nil {
			return nil, mapProductCloudFeedErr(err)
		}
		out := &listProductCloudFeedsOutput{}
		out.Body.CloudFeeds = make([]productCloudFeedBody, 0, len(items))
		for i := range items {
			out.Body.CloudFeeds = append(out.Body.CloudFeeds, toProductCloudFeedBody(&items[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-product-cloud-feed",
		Method:      http.MethodPut,
		Path:        "/products/{namespace}/{id}/cloud-feeds/{driver}",
		Summary:     "Name a cloud that feeds a product",
		Description: "Says a cloud driver also feeds the product, and the match key the cloud names its devices by, or revises the key of a feed already there (the line is addressed by driver, so the write is idempotent). Official products are read-only (422); an unknown product is a 404, and an unknown driver or a match key that is no registered property type is a 422. Gated by product:update.",
	}, "product", "update"), func(ctx context.Context, in *setProductCloudFeedInput) (*productCloudFeedOutput, error) {
		f, err := gw.SetProductCloudFeed(ctx, actorID(ctx), in.ID, in.Driver, in.Body.MatchKey)
		if err != nil {
			return nil, mapProductCloudFeedErr(err)
		}
		return &productCloudFeedOutput{Body: toProductCloudFeedBody(f)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-product-cloud-feed",
		Method:        http.MethodDelete,
		Path:          "/products/{namespace}/{id}/cloud-feeds/{driver}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Take a cloud off a product's feeds",
		Description:   "Removes one cloud from the product's feeds. Devices already linked to that cloud keep their link. A cloud that does not feed the product is a 404, and an official product is read-only (422). Gated by product:delete.",
	}), "product", "delete"), func(ctx context.Context, in *productCloudFeedPathInput) (*struct{}, error) {
		if err := gw.DeleteProductCloudFeed(ctx, actorID(ctx), in.ID, in.Driver); err != nil {
			return nil, mapProductCloudFeedErr(err)
		}
		return nil, nil
	})
}
