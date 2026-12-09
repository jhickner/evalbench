package main

import "math"

type PassStats struct {
	K        int      `json:"k"`
	PassAt1  *float64 `json:"pass_at_1"`
	PassAtK  *float64 `json:"pass_at_k"`
	PassHatK *float64 `json:"pass_hat_k"`
	Short    int      `json:"short,omitempty"`
}

type cell struct{ n, c int }

func comb(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	r := 1.0
	for i := 1; i <= k; i++ {
		r = r * float64(n-k+i) / float64(i)
	}
	return r
}

func passAt(n, c, k int) float64 {
	k = min(k, n)
	return 1 - comb(n-c, k)/comb(n, k)
}

func passHat(n, c, k int) float64 {
	k = min(k, n)
	return comb(c, k) / comb(n, k)
}

func passStats(cells map[string]cell, k int) PassStats {
	ps := PassStats{K: k}
	var p1, pk, phk float64
	m := 0
	for _, c := range cells {
		if c.n == 0 {
			continue
		}
		m++
		p1 += float64(c.c) / float64(c.n)
		pk += passAt(c.n, c.c, k)
		phk += passHat(c.n, c.c, k)
		if c.n < k {
			ps.Short++
		}
	}
	if m > 0 {
		a, b, c := p1/float64(m), pk/float64(m), phk/float64(m)
		ps.PassAt1, ps.PassAtK, ps.PassHatK = &a, &b, &c
	}
	return ps
}

type Outcomes struct {
	PassStats
	PassRate      *float64       `json:"pass_rate"`
	CI            *[2]float64    `json:"ci"`
	Timeouts      int            `json:"timeouts"`
	MeanMS        int64          `json:"mean_ms"`
	TimePerPassMS int64          `json:"time_per_pass_ms"`
	CostPerRep    float64        `json:"cost_per_rep"`
	CostPerPass   float64        `json:"cost_per_pass"`
	Labels        map[string]int `json:"labels,omitempty"`
}

func wilson(k, n int) [2]float64 {
	if n == 0 {
		return [2]float64{0, 1}
	}
	const z = 1.96
	nf := float64(n)
	p := float64(k) / nf
	d := 1 + z*z/nf
	c := p + z*z/(2*nf)
	w := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf))
	return [2]float64{max(0, (c-w)/d), min(1, (c+w)/d)}
}

type outcomeAcc struct {
	cells  map[string]cell
	reps   int
	passes int
	errors int
	ms     int64
	cost   float64
	o      Outcomes
}

func newOutcomeAcc() *outcomeAcc {
	return &outcomeAcc{cells: map[string]cell{}, o: Outcomes{Labels: map[string]int{}}}
}

func (a *outcomeAcc) add(key string, pass, errored, timedOut bool, ms int64, cost float64, labels []string) {
	c := a.cells[key]
	a.reps++
	a.ms += ms
	a.cost += cost
	if errored {
		a.errors++
	} else {
		c.n++
	}
	if timedOut {
		a.o.Timeouts++
	}
	if pass && !errored {
		c.c++
		a.passes++
	} else {
		for _, l := range labels {
			a.o.Labels[l]++
		}
	}
	a.cells[key] = c
}

func (a *outcomeAcc) done(k int) Outcomes {
	o := a.o
	o.PassStats = passStats(a.cells, max(k, 1))
	if n := a.reps - a.errors; n > 0 {
		r, ci := float64(a.passes)/float64(n), wilson(a.passes, n)
		o.PassRate, o.CI = &r, &ci
	}
	if a.reps > 0 {
		o.MeanMS = a.ms / int64(a.reps)
		o.CostPerRep = a.cost / float64(a.reps)
	}
	if a.passes > 0 {
		o.TimePerPassMS = a.ms / int64(a.passes)
		o.CostPerPass = a.cost / float64(a.passes)
	}
	if len(o.Labels) == 0 {
		o.Labels = nil
	}
	return o
}
