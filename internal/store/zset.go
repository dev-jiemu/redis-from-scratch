package store

import "math/rand"

const (
	maxSkipListLevel = 32
	skipListP        = 0.25
)

// skipListLevel is one forward pointer with its span (number of nodes jumped).
type skipListLevel struct {
	forward *skipListNode
	span    int64
}

// skipListNode is one node of the skip list.
type skipListNode struct {
	member   string
	score    float64
	backward *skipListNode
	levels   []skipListLevel
}

// skipList is a sorted, doubly-linked multi-level list ordered by (score ASC,
// member ASC). It supports O(log N) insert, delete, and rank-based access.
type skipList struct {
	header *skipListNode
	tail   *skipListNode
	len    int64
	level  int
}

func newSkipListNode(level int, score float64, member string) *skipListNode {
	return &skipListNode{
		score:  score,
		member: member,
		levels: make([]skipListLevel, level),
	}
}

func newSkipList() *skipList {
	return &skipList{
		header: newSkipListNode(maxSkipListLevel, 0, ""),
		level:  1,
	}
}

func (sl *skipList) randomLevel() int {
	lvl := 1
	for lvl < maxSkipListLevel && rand.Float64() < skipListP {
		lvl++
	}
	return lvl
}

// lessThan reports whether (nodeScore, nodeMember) < (score, member).
func lessThan(nodeScore float64, nodeMember string, score float64, member string) bool {
	if nodeScore != score {
		return nodeScore < score
	}
	return nodeMember < member
}

// insert adds (score, member) to the skip list. The caller must ensure the
// member does not already exist (use ZSet.Add which checks the dict first).
func (sl *skipList) insert(score float64, member string) {
	update := make([]*skipListNode, maxSkipListLevel)
	rank := make([]int64, maxSkipListLevel)

	x := sl.header
	for i := sl.level - 1; i >= 0; i-- {
		if i == sl.level-1 {
			rank[i] = 0
		} else {
			rank[i] = rank[i+1]
		}
		for x.levels[i].forward != nil &&
			lessThan(x.levels[i].forward.score, x.levels[i].forward.member, score, member) {
			rank[i] += x.levels[i].span
			x = x.levels[i].forward
		}
		update[i] = x
	}

	lvl := sl.randomLevel()
	if lvl > sl.level {
		for i := sl.level; i < lvl; i++ {
			rank[i] = 0
			update[i] = sl.header
			update[i].levels[i].span = sl.len
		}
		sl.level = lvl
	}

	x = newSkipListNode(lvl, score, member)
	for i := 0; i < lvl; i++ {
		x.levels[i].forward = update[i].levels[i].forward
		update[i].levels[i].forward = x

		// rank[0] is the rank of update[0]; rank of x is rank[0]+1.
		x.levels[i].span = update[i].levels[i].span - (rank[0] - rank[i])
		update[i].levels[i].span = rank[0] - rank[i] + 1
	}

	// Levels above the new node: they now span one more node.
	for i := lvl; i < sl.level; i++ {
		update[i].levels[i].span++
	}

	if update[0] == sl.header {
		x.backward = nil
	} else {
		x.backward = update[0]
	}
	if x.levels[0].forward != nil {
		x.levels[0].forward.backward = x
	} else {
		sl.tail = x
	}

	sl.len++
}

func (sl *skipList) deleteNode(x *skipListNode, update []*skipListNode) {
	for i := 0; i < sl.level; i++ {
		if update[i].levels[i].forward == x {
			update[i].levels[i].span += x.levels[i].span - 1
			update[i].levels[i].forward = x.levels[i].forward
		} else {
			update[i].levels[i].span--
		}
	}
	if x.levels[0].forward != nil {
		x.levels[0].forward.backward = x.backward
	} else {
		sl.tail = x.backward
	}
	for sl.level > 1 && sl.header.levels[sl.level-1].forward == nil {
		sl.level--
	}
	sl.len--
}

// delete removes (score, member) from the skip list. Reports whether the node
// was found and removed.
func (sl *skipList) delete(score float64, member string) bool {
	update := make([]*skipListNode, maxSkipListLevel)

	x := sl.header
	for i := sl.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil &&
			lessThan(x.levels[i].forward.score, x.levels[i].forward.member, score, member) {
			x = x.levels[i].forward
		}
		update[i] = x
	}

	x = x.levels[0].forward
	if x == nil || x.score != score || x.member != member {
		return false
	}
	sl.deleteNode(x, update)
	return true
}

// getNodeByRank returns the node at 1-indexed rank r, or nil.
func (sl *skipList) getNodeByRank(r int64) *skipListNode {
	var traversed int64
	x := sl.header
	for i := sl.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil && traversed+x.levels[i].span <= r {
			traversed += x.levels[i].span
			x = x.levels[i].forward
		}
		if traversed == r {
			return x
		}
	}
	return nil
}

// rangeSpec describes a score range for ZRANGEBYSCORE.
type rangeSpec struct {
	min, max     float64
	minEx, maxEx bool
}

func (rs rangeSpec) inMin(score float64) bool {
	if rs.minEx {
		return score > rs.min
	}
	return score >= rs.min
}

func (rs rangeSpec) inMax(score float64) bool {
	if rs.maxEx {
		return score < rs.max
	}
	return score <= rs.max
}

// getFirstInScoreRange returns the first node satisfying rs, or nil.
func (sl *skipList) getFirstInScoreRange(rs rangeSpec) *skipListNode {
	x := sl.header
	for i := sl.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil && !rs.inMin(x.levels[i].forward.score) {
			x = x.levels[i].forward
		}
	}
	x = x.levels[0].forward
	if x == nil || !rs.inMax(x.score) {
		return nil
	}
	return x
}

// ZSet is the sorted set type: a dict for O(1) score lookup and a skip list
// for O(log N) ordered operations, mirroring Redis's dual-structure design.
type ZSet struct {
	dict map[string]float64
	sl   *skipList
}

func NewZSetValue() *ZSet {
	return &ZSet{
		dict: make(map[string]float64),
		sl:   newSkipList(),
	}
}

// Add adds or updates a member with score. Returns true if the member is new.
func (z *ZSet) Add(score float64, member string) bool {
	if old, ok := z.dict[member]; ok {
		if old != score {
			z.sl.delete(old, member)
			z.dict[member] = score
			z.sl.insert(score, member)
		}
		return false
	}
	z.dict[member] = score
	z.sl.insert(score, member)
	return true
}

// Remove deletes member. Reports whether the member existed.
func (z *ZSet) Remove(member string) bool {
	score, ok := z.dict[member]
	if !ok {
		return false
	}
	delete(z.dict, member)
	z.sl.delete(score, member)
	return true
}

// Score returns the score of member and whether it was found.
func (z *ZSet) Score(member string) (float64, bool) {
	s, ok := z.dict[member]
	return s, ok
}

// Len returns the number of members.
func (z *ZSet) Len() int {
	return len(z.dict)
}

// ZEntry is one member with its score.
type ZEntry struct {
	Member string
	Score  float64
}

// RangeByRank returns entries at 0-indexed [start, stop] (negative = from
// end). Returns nil when the range is empty.
func (z *ZSet) RangeByRank(start, stop int64) []ZEntry {
	n := z.sl.len
	if start < 0 {
		start += n
	}
	if stop < 0 {
		stop += n
	}
	if start < 0 {
		start = 0
	}
	if stop >= n {
		stop = n - 1
	}
	if start > stop {
		return nil
	}
	x := z.sl.getNodeByRank(start + 1) // 1-indexed
	if x == nil {
		return nil
	}
	count := int(stop - start + 1)
	result := make([]ZEntry, 0, count)
	for x != nil && len(result) < count {
		result = append(result, ZEntry{x.member, x.score})
		x = x.levels[0].forward
	}
	return result
}

// RangeByScore returns entries with scores in [min, max] (use minEx/maxEx for
// exclusive bounds). Returns nil when the range produces no results.
func (z *ZSet) RangeByScore(rs rangeSpec) []ZEntry {
	x := z.sl.getFirstInScoreRange(rs)
	if x == nil {
		return nil
	}
	var result []ZEntry
	for x != nil && rs.inMax(x.score) {
		result = append(result, ZEntry{x.member, x.score})
		x = x.levels[0].forward
	}
	return result
}

// NewRangeSpec constructs a rangeSpec. Exported for use by the command layer.
func NewRangeSpec(min, max float64, minEx, maxEx bool) rangeSpec {
	return rangeSpec{min: min, max: max, minEx: minEx, maxEx: maxEx}
}
