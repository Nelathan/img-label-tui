package imagecache

type Item struct {
	PNGBase64 string
	Wpx       int
	Hpx       int
}

type Cache struct {
	items map[int]Item
}

func New() Cache {
	return Cache{items: make(map[int]Item)}
}

func (c *Cache) Reset() {
	c.items = make(map[int]Item)
}

func (c *Cache) Get(idx int) (Item, bool) {
	if c.items == nil {
		return Item{}, false
	}
	it, ok := c.items[idx]
	return it, ok
}

func (c *Cache) Has(idx int) bool {
	_, ok := c.Get(idx)
	return ok
}

func (c *Cache) Put(idx int, item Item, current int, navDir int, total int) {
	if c.items == nil {
		c.items = make(map[int]Item)
	}
	c.items[idx] = item
	c.evict(current, navDir, total)
}

func (c *Cache) evict(current int, navDir int, total int) {
	const baseRadius = 2
	const lookAhead = 10
	const lookBehind = 3
	const hardCap = 20

	keep := map[int]bool{}
	for d := -baseRadius; d <= baseRadius; d++ {
		k := current + d
		if k >= 0 && k < total {
			keep[k] = true
		}
	}

	dir := navDir
	if dir == 0 {
		dir = 1
	}
	for step := 1; step <= lookAhead; step++ {
		k := current + dir*step
		if k >= 0 && k < total {
			keep[k] = true
		}
	}
	for step := 1; step <= lookBehind; step++ {
		k := current - dir*step
		if k >= 0 && k < total {
			keep[k] = true
		}
	}

	for k := range c.items {
		if !keep[k] {
			delete(c.items, k)
		}
	}

	for len(c.items) > hardCap {
		farthest := -1
		maxDist := -1
		for k := range c.items {
			d := k - current
			if d < 0 {
				d = -d
			}
			if d > maxDist {
				maxDist = d
				farthest = k
			}
		}
		if farthest == -1 {
			break
		}
		delete(c.items, farthest)
	}
}

func PrefetchIndices(current int, navDir int, total int) []int {
	var out []int
	add := func(i int) {
		if i < 0 || i >= total {
			return
		}
		out = append(out, i)
	}

	add(current - 1)
	add(current + 1)

	dir := navDir
	if dir == 0 {
		dir = 1
	}
	for step := 2; step <= 10; step++ {
		add(current + dir*step)
	}

	return out
}
