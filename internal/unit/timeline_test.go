package unit

import (
	"reflect"
	"testing"
)

const minute = 60_000

func sp(status string, fromMin, toMin int64) StatusSpan {
	return StatusSpan{Status: status, From: fromMin * minute, To: toMin * minute}
}

// Ported one to one from D:unit-history.test.ts.
func TestCompactSpans(t *testing.T) {
	cases := []struct {
		name string
		in   []StatusSpan
		min  int64
		want []StatusSpan
	}{
		{
			"short queue delay is absorbed into operating, the same status merges",
			[]StatusSpan{sp("operating", 0, 30), sp("delay", 30, 31), sp("operating", 31, 60)},
			5 * minute,
			[]StatusSpan{sp("operating", 0, 60)},
		},
		{
			"long spans stay apart",
			[]StatusSpan{sp("operating", 0, 30), sp("standby", 30, 90), sp("operating", 90, 120)},
			5 * minute,
			[]StatusSpan{sp("operating", 0, 30), sp("standby", 30, 90), sp("operating", 90, 120)},
		},
		{
			"a short span at the start goes with the next long one",
			[]StatusSpan{sp("delay", 0, 2), sp("operating", 2, 60)},
			5 * minute,
			[]StatusSpan{sp("operating", 0, 60)},
		},
		{
			"a gap without data is not closed",
			[]StatusSpan{sp("operating", 0, 30), sp("operating", 40, 60)},
			5 * minute,
			[]StatusSpan{sp("operating", 0, 30), sp("operating", 40, 60)},
		},
		{"an empty span is dropped", []StatusSpan{sp("operating", 5, 5)}, minute, []StatusSpan{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := compactSpans(c.in, c.min); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestTimelineByDay(t *testing.T) {
	day := int64(24 * 60)
	t.Run("a span over midnight is cut into two days", func(t *testing.T) {
		got := timelineByDay([]StatusSpan{sp("standby", day-60, day+60)}, []int64{0, day * minute}, 5*minute)
		want := [][]StatusSpan{{sp("standby", day-60, day)}, {sp("standby", day, day+60)}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("a day without data is an empty list, not null", func(t *testing.T) {
		got := timelineByDay(nil, []int64{0}, minute)
		if len(got) != 1 || got[0] == nil || len(got[0]) != 0 {
			t.Errorf("got %#v, want one empty non-nil list", got)
		}
	})
	t.Run("unsorted input is sorted first", func(t *testing.T) {
		got := timelineByDay([]StatusSpan{sp("standby", 60, 120), sp("operating", 0, 60)}, []int64{0}, minute)
		want := [][]StatusSpan{{sp("operating", 0, 60), sp("standby", 60, 120)}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}
