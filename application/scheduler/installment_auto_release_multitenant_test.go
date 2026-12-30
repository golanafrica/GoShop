package scheduler

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type mtShopLister struct {
	shops []*entity.Shop
	calls int
	err   error
}

func (m *mtShopLister) FindAllShopsAdmin(_ context.Context, _ *repository.ShopAdminFilters) ([]*entity.Shop, int, error) {
	m.calls++
	if m.err != nil {
		return nil, 0, m.err
	}
	return m.shops, len(m.shops), nil
}

type mtOrderRepo struct {
	repository.OrderRepository
	findAllFn func(ctx context.Context) ([]*entity.Order, error)
}

func (m *mtOrderRepo) FindAll(ctx context.Context) ([]*entity.Order, error) {
	return m.findAllFn(ctx)
}

func TestInstallmentAutoReleaseScheduler_MultiTenantPaginationAndIsolation(t *testing.T) {
	shop1 := &entity.Shop{ID: uuid.New(), Name: "Shop 1"}
	shop2 := &entity.Shop{ID: uuid.New(), Name: "Shop 2"}

	shopRepo := &mtShopLister{shops: []*entity.Shop{shop1, shop2}}
	var seenShopIDs []uuid.UUID
	orderRepo := &mtOrderRepo{
		findAllFn: func(ctx context.Context) ([]*entity.Order, error) {
			shop, err := tenant.FromContext(ctx)
			require.NoError(t, err)
			seenShopIDs = append(seenShopIDs, shop.ID)
			if shop.ID == shop1.ID {
				return nil, errors.New("boom shop1")
			}
			return []*entity.Order{}, nil
		},
	}

	s := NewInstallmentAutoReleaseScheduler(
		orderRepo,
		nil,
		nil,
		nil,
		nil,
		zerolog.Nop(),
	).WithShopRepo(shopRepo)

	summary, err := s.RunAutoReleaseWithSummary(context.Background())
	require.Error(t, err)
	require.ErrorContains(t, err, "boom shop1")
	require.Equal(t, 1, shopRepo.calls)
	require.GreaterOrEqual(t, summary.ShopsProcessed, 2)
	require.Equal(t, 1, summary.ShopFailures)
	require.Equal(t, []uuid.UUID{shop1.ID, shop2.ID}, seenShopIDs)
}

func TestInstallmentAutoReleaseScheduler_MonoTenantContextSkipsShopListing(t *testing.T) {
	shop1 := &entity.Shop{ID: uuid.New(), Name: "Shop 1"}

	shopRepo := &mtShopLister{shops: []*entity.Shop{shop1}}
	var called int
	orderRepo := &mtOrderRepo{
		findAllFn: func(ctx context.Context) ([]*entity.Order, error) {
			called++
			shop, err := tenant.FromContext(ctx)
			require.NoError(t, err)
			require.Equal(t, shop1.ID, shop.ID)
			return []*entity.Order{}, nil
		},
	}

	s := NewInstallmentAutoReleaseScheduler(
		orderRepo,
		nil,
		nil,
		nil,
		nil,
		zerolog.Nop(),
	).WithShopRepo(shopRepo)

	ctx := tenant.WithTenant(context.Background(), shop1)
	err := s.RunAutoRelease(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, shopRepo.calls)
	require.Equal(t, 1, called)
}
