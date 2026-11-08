package antifraud

// The link graph: accounts and identifiers form a bipartite graph. Two
// accounts are linked when the weights of the identifiers they share add up
// to LinkThreshold or more; clusters are connected components of that
// relation, kept with union-find (links are only ever added). Identifiers are
// fixed at signup, so linking happens once per account.

func (w *World) find(i int) int {
	for w.parent[i] != i {
		w.parent[i] = w.parent[w.parent[i]]
		i = w.parent[i]
	}
	return i
}

func (w *World) union(a, b int) {
	ra, rb := w.find(a-FirstAccount), w.find(b-FirstAccount)
	if ra == rb {
		return
	}
	if len(w.members[ra]) < len(w.members[rb]) {
		ra, rb = rb, ra
	}
	w.parent[rb] = ra
	w.members[ra] = append(w.members[ra], w.members[rb]...)
	w.members[rb] = nil
}

// link joins a new account with every account it shares enough with.
func (w *World) link(a *Account) {
	type pair struct {
		b int
		s float64
	}
	var ps []pair
	for _, x := range a.IDs {
		id := w.Ident(x)
		for _, b := range id.Accs {
			if b == a.ID {
				continue
			}
			found := false
			for i := range ps {
				if ps[i].b == b {
					ps[i].s += Weight[id.Kind]
					found = true
					break
				}
			}
			if !found {
				ps = append(ps, pair{b, Weight[id.Kind]})
			}
		}
	}
	for _, p := range ps {
		if p.s >= LinkThreshold-1e-9 {
			w.union(a.ID, p.b)
		}
	}
}

// Cluster returns the accounts linked with id (id included), in a stable order.
func (w *World) Cluster(id int) []int { return w.members[w.find(id-FirstAccount)] }

// Linked reports whether two accounts are in the same cluster.
func (w *World) Linked(a, b int) bool {
	return w.find(a-FirstAccount) == w.find(b-FirstAccount)
}

func (w *World) mark() int {
	w.stampN++
	return w.stampN
}

// Links describes a cluster for explanations: how many other accounts and
// through how many shared devices, cards and phones.
type Links struct {
	N     int `json:"n"`
	Dev   int `json:"dev"`
	Card  int `json:"card"`
	Phone int `json:"phone"`
}

// ClusterLinks counts the shared strong identifiers inside the cluster of id.
func (w *World) ClusterLinks(id int) Links {
	cl := w.Cluster(id)
	ln := Links{N: len(cl) - 1}
	if ln.N == 0 {
		return ln
	}
	m := w.mark()
	for _, a := range cl {
		for _, x := range w.Acc(a).IDs {
			idn := w.Ident(x)
			if idn.Kind == Network || len(idn.Accs) < 2 || w.stamp[x-1] == m {
				continue
			}
			w.stamp[x-1] = m
			switch idn.Kind {
			case Device:
				ln.Dev++
			case Card:
				ln.Card++
			case Phone:
				ln.Phone++
			}
		}
	}
	return ln
}

// SharedKinds is the set of strong identifier kinds account a shares with
// anyone, as a bit mask (1<<Device | 1<<Card | 1<<Phone).
func (w *World) SharedKinds(a *Account) int {
	mask := 0
	for _, x := range a.IDs {
		idn := w.Ident(x)
		if idn.Kind != Network && len(idn.Accs) > 1 {
			mask |= 1 << idn.Kind
		}
	}
	return mask
}

// SameNetwork counts accounts outside a's cluster seen on a's networks: the
// weak signal (home Wi-Fi, office NAT, a mobile operator).
func (w *World) SameNetwork(a *Account) int {
	m := w.mark()
	n := 0
	root := w.find(a.ID - FirstAccount)
	for _, x := range a.IDs {
		idn := w.Ident(x)
		if idn.Kind != Network {
			continue
		}
		for _, b := range idn.Accs {
			bi := b - FirstAccount
			if b == a.ID || w.find(bi) == root || w.stamp2(bi, m) {
				continue
			}
			n++
		}
	}
	return n
}

// stamp2 marks account index i in a separate scratch slice; true if it was
// already marked with m.
func (w *World) stamp2(i, m int) bool {
	for len(w.astamp) <= i {
		w.astamp = append(w.astamp, 0)
	}
	if w.astamp[i] == m {
		return true
	}
	w.astamp[i] = m
	return false
}

// MaxOn returns the largest number of accounts on one identifier of kind k
// that a uses — what naive rules look at.
func (w *World) MaxOn(a *Account, k Kind) int {
	best := 0
	for _, x := range a.IDs {
		idn := w.Ident(x)
		if idn.Kind == k && len(idn.Accs) > best {
			best = len(idn.Accs)
		}
	}
	return best
}

// recentCount counts ticks in ts within (now-window, now].
func recentCount(ts []int, now, window int) int {
	n := 0
	for i := len(ts) - 1; i >= 0; i-- {
		if ts[i] > now-window {
			n++
		} else {
			break
		}
	}
	return n
}
