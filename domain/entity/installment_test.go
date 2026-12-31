package entity

import (
	"reflect"
	"testing"
)

func TestCalculateInstallmentAmount_InvalidTranches(t *testing.T) {
	for _, nb := range []int{0, -1, -5} {
		got := CalculateInstallmentAmount(100000, nb)
		if got != nil {
			t.Errorf("CalculateInstallmentAmount(100000, %d) = %v, want nil", nb, got)
		}
	}
}

func TestCalculateInstallmentAmount_FCFAWholeUnits(t *testing.T) {
	tests := []struct {
		name       string
		totalCents int64
		nbTranches int
		want       []int64
	}{
		{
			name:       "1000 FCFA in 3 tranches",
			totalCents: 100000,
			nbTranches: 3,
			want:       []int64{33300, 33300, 33400},
		},
		{
			name:       "10000 FCFA in 3 tranches",
			totalCents: 1000000,
			nbTranches: 3,
			want:       []int64{333300, 333300, 333400},
		},
		{
			name:       "100 FCFA in 2 tranches",
			totalCents: 10000,
			nbTranches: 2,
			want:       []int64{5000, 5000},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CalculateInstallmentAmount(tc.totalCents, tc.nbTranches)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			var sum int64
			for i, amount := range got {
				if amount%100 != 0 {
					t.Errorf("tranche %d amount %d is not an exact multiple of 100", i, amount)
				}
				sum += amount
			}
			if sum != tc.totalCents {
				t.Errorf("sum = %d, want %d", sum, tc.totalCents)
			}
		})
	}
}

func TestCalculateInstallmentAmount_SmallOrNonMultipleOf100(t *testing.T) {
	tests := []struct {
		name       string
		totalCents int64
		nbTranches int
		want       []int64
	}{
		{
			name:       "100 centimes in 3 tranches",
			totalCents: 100,
			nbTranches: 3,
			want:       []int64{33, 33, 34},
		},
		{
			name:       "1001 centimes in 3 tranches",
			totalCents: 1001,
			nbTranches: 3,
			want:       []int64{333, 333, 335},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CalculateInstallmentAmount(tc.totalCents, tc.nbTranches)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			var sum int64
			for _, amount := range got {
				sum += amount
			}
			if sum != tc.totalCents {
				t.Errorf("sum = %d, want %d", sum, tc.totalCents)
			}
		})
	}
}
