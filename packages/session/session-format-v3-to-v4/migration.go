// Port of DSH packages/session/session-format-v3-to-v4/src/migration.ts.
//
// Append historical child facts after converting V3 source events to V4.

package sessionformatv3tov4

import (
	"sort"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func v3ToV4Declaration() *sf.Migration {
	return &sf.Migration{
		Name:        "@deepseek-ai/dsh-session-format-v3-to-v4",
		FromVersion: 3,
		ToVersion:   4,
		MigrateHeader: func(header sf.Header) (sf.Header, error) {
			if err := assertReleasedV3Header(header); err != nil {
				return nil, err
			}
			return header.With("version", 4), nil
		},
		CreateStage: func(sf.MigrationStageInput) (sf.MigrationStage, error) {
			return nil, sf.Unsupportedf("V3 catalog migration requires explicit historical child facts, including an empty array for a parent without children")
		},
		ValidateTargetHeader: func(header sf.Header) error { return AssertReleasedV4Header(header) },
	}
}

// SessionFormatV3ToV4 is the header-only migration declaration; body
// restoration requires explicit child evidence (CreateSessionFormatV3ToV4).
var SessionFormatV3ToV4 = sf.MustDefineSessionFormatMigration(v3ToV4Declaration())

// CreateSessionFormatV3ToV4 binds one parent's historical child evidence to its
// V3→V4 migration. children is retained unchanged for the lifetime of the
// declaration; an empty slice declares no children.
func CreateSessionFormatV3ToV4(children []sf.Value) *sf.Migration {
	declaration := *SessionFormatV3ToV4
	declaration.CreateStage = func(input sf.MigrationStageInput) (sf.MigrationStage, error) {
		stage, err := newReleasedV3ToV4Stage(input, children)
		if err != nil {
			return nil, err
		}
		return stage, nil
	}
	return sf.MustDefineSessionFormatMigration(&declaration)
}

type releasedV3ToV4Stage struct {
	input                     sf.MigrationStageInput
	headerInheritedEventCount sf.OptionalCount
	candidates                []*sf.Object
	catalogs                  []sf.Value
	cut                       sf.OptionalCount
	sourceCut                 sf.OptionalCount
	mapping                   []int
	turn                      sf.Value // number | undefined
	stepOpen                  bool
	nextTurnSpliced           bool
	nextSeq                   int
	time                      sf.Value
	foreignDeliverySeq        *int
}

func newReleasedV3ToV4Stage(input sf.MigrationStageInput, children []sf.Value) (*releasedV3ToV4Stage, error) {
	candidates := make([]*sf.Object, len(children))
	for i, child := range children {
		source, err := ChildCatalogSource(child)
		if err != nil {
			return nil, err
		}
		candidates[i] = source
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		lc, _ := sf.AsNumber(left.At("childCreatedAt"))
		rc, _ := sf.AsNumber(right.At("childCreatedAt"))
		if lc != rc {
			return lc < rc
		}
		return sf.CompareUTF16(jsString(left.At("childId")), jsString(right.At("childId"))) < 0
	})
	s := &releasedV3ToV4Stage{input: input, candidates: candidates, turn: sf.Undefined, time: input.SourceHeader.At("createdAt")}
	if input.SourceHeader.At("isSeeded") != true {
		s.cut = sf.Count(0)
		s.headerInheritedEventCount = sf.Count(0)
	}
	s.sourceCut = s.cut
	return s, nil
}

func (s *releasedV3ToV4Stage) HeaderInheritedEventCount() sf.OptionalCount {
	return s.headerInheritedEventCount
}

func (s *releasedV3ToV4Stage) TransformEvent(event sf.Event, context sf.MigrationContext) error {
	if !numEq(event.At("seq"), len(s.mapping)) {
		return sf.Errorf("V3 source events must be dense")
	}
	eventSeq := len(s.mapping)
	typ := sf.EventType(event)
	if interrupted, ok := s.observeRestart(event); ok {
		turnEnd := sf.NewObject(
			"type", "turn/end", "seq", s.nextSeq, "time", event.At("time"),
			"data", sf.NewObject("turn", interrupted, "reason", sf.NewObject("kind", "interrupted")),
		)
		s.nextSeq++
		if err := context.EmitEvent(turnEnd); err != nil {
			return err
		}
	}
	targetSeq := s.nextSeq
	s.nextSeq++
	s.time = event.At("time")
	if data, ok := sf.AsObject(event.At("data")); typ == "session/end-seed" && ok && data.At("inherited") == true {
		if s.input.SourceHeader.At("isSeeded") != true {
			return sf.Errorf("unseeded format v3 Session contains an inherited end-seed marker")
		}
		s.sourceCut = sf.Count(eventSeq)
		s.cut = sf.Count(targetSeq)
		s.catalogs = s.catalogs[:0]
	} else if typ == "subagent/catalog" {
		s.catalogs = append(s.catalogs, event.At("data"))
	}
	deliveryID, active, err := ValidateDeliveryAccepted(event, 3)
	if err != nil {
		return err
	}
	if typ == "session-log-deepseek/delivery-accepted" {
		if numEq(obj(event.At("data")).At("sessionFormatVersion"), 4) {
			return sf.Unsupportedf("format v3 delivery marker claims target format v4")
		}
		if active && deliveryID != sf.HeaderID(s.input.SourceHeader) {
			s.foreignDeliverySeq = intPtr(eventSeq)
		}
	}
	opaque := NamespaceV3OpaqueEvent(event)
	if opaque != event {
		// Unknown ignorable events keep their unvalidated envelope references: V3 admission never checked
		// `sourceEventSeqs` or `surfaceOp` on them and native V4 does not interpret either, so only `seq` moves.
		s.mapping = append(s.mapping, targetSeq)
		if numEq(opaque.At("seq"), targetSeq) {
			return context.EmitEvent(opaque)
		}
		return context.EmitEvent(opaque.With("seq", targetSeq))
	}
	if !ReleasedV3EventTypes[typ] {
		return sf.Unsupportedf("format v3 contains unknown event type %s at seq %d", sf.Stringify(event.At("type")), eventSeq)
	}
	remapped, err := RemapV3References(event, targetSeq, s.mapping)
	if err != nil {
		return err
	}
	s.mapping = append(s.mapping, targetSeq)
	rewritten, err := MapEventMessages(remapped, func(message *sf.Object) (*sf.Object, error) {
		source, ok := sf.AsObject(message.At("source"))
		if !ok {
			return message, nil
		}
		converted, err := RewriteV3MessageSource(source, eventSeq, message.At("role"))
		if err != nil {
			return nil, err
		}
		if converted == source {
			return message, nil
		}
		return message.With("source", converted), nil
	})
	if err != nil {
		return err
	}
	lifted, err := LiftToolResult(rewritten)
	if err != nil {
		return err
	}
	migrated, err := MigrateV3EventContent(lifted)
	if err != nil {
		return err
	}
	return context.EmitEvent(migrated)
}

func (s *releasedV3ToV4Stage) TransformRun(run sf.EventRun, context sf.MigrationContext) error {
	for event := range run.Expand() {
		if err := s.TransformEvent(event, context); err != nil {
			return err
		}
	}
	return nil
}

func (s *releasedV3ToV4Stage) observeRestart(event sf.Event) (sf.Value, bool) {
	typ := sf.EventType(event)
	data, dataOK := sf.AsObject(event.At("data"))
	var interrupted sf.Value
	restart := false
	if typ == "turn/start" && !sf.IsUndefined(s.turn) && !s.stepOpen && s.nextTurnSpliced && dataOK {
		current, _ := sf.AsNumber(s.turn)
		if sf.StrictEqual(data.At("turn"), current+1) {
			interrupted, restart = s.turn, true
		}
	}
	s.nextTurnSpliced = false
	if typ == "agent/inbox/spliced" && dataOK && data.At("target") == "next-turn" {
		if inserted, ok := sf.AsArray(data.At("inserted")); ok && len(inserted) > 0 {
			s.nextTurnSpliced = true
		}
	}
	switch {
	case typ == "turn/start" && dataOK && sf.TypeOf(data.At("turn")) == "number":
		s.turn = data.At("turn")
	case typ == "turn/end":
		// Target validation refuses a turn boundary that crosses an open step, so only `step/*` clears `stepOpen`.
		s.turn = sf.Undefined
	case typ == "step/start":
		s.stepOpen = true
	case typ == "step/end":
		s.stepOpen = false
	}
	return interrupted, restart
}

func (s *releasedV3ToV4Stage) Finish(context sf.MigrationContext) (int, error) {
	cut, err := sf.SessionFormatCount(s.cut.AsValue(), "V3 inherited event count")
	if err != nil {
		return 0, err
	}
	sourceCut, err := sf.SessionFormatCount(s.sourceCut.AsValue(), "V3 source inherited event count")
	if err != nil {
		return 0, err
	}
	// Catalog payloads belong to this Session only after the final inherited cut.
	existingCatalogs := map[string]*sf.Object{}
	for _, data := range s.catalogs {
		fact, err := CatalogFact(data, "")
		if err != nil {
			return 0, err
		}
		id := jsString(fact.At("childId"))
		if _, dup := existingCatalogs[id]; dup {
			return 0, sf.Unsupportedf("duplicate catalog child %s", id)
		}
		existingCatalogs[id] = fact
	}
	if s.input.SourceInheritedEventCount.Known && sourceCut != s.input.SourceInheritedEventCount.Value {
		return 0, sf.Errorf("format v3 inherited cut disagrees with its source marker")
	}
	if s.foreignDeliverySeq != nil &&
		(sf.IsUndefined(s.input.SourceHeader.At("parentSession")) || *s.foreignDeliverySeq >= sourceCut) {
		return 0, sf.Errorf("current-generation delivery marker names the wrong Session")
	}
	for _, source := range s.candidates {
		id := jsString(source.At("childId"))
		existing := existingCatalogs[id]
		fact, err := ChildCatalogFact(source)
		if err != nil {
			return 0, err
		}
		if existing != nil {
			if !sf.StrictEqual(existing.At("childCreatedAt"), source.At("childCreatedAt")) {
				return 0, sf.Unsupportedf("%s conflicts with its parent catalog", ChildCatalogSubject(source))
			}
			if fact != nil {
				for _, key := range []string{"mode", "label"} {
					if !sf.StrictEqual(existing.At(key), fact.At(key)) {
						return 0, sf.Unsupportedf("%s conflicts with its parent catalog", ChildCatalogSubject(source))
					}
				}
			}
			continue
		}
		entry := fact
		if entry == nil {
			entry = sf.NewObject("version", 1, "childId", id, "childCreatedAt", source.At("childCreatedAt"), "mode", "unknown")
		}
		existingCatalogs[id] = entry
		event := sf.NewObject("type", "subagent/catalog", "seq", s.nextSeq, "time", s.time, "data", entry)
		s.nextSeq++
		if err := context.EmitEvent(event); err != nil {
			return 0, err
		}
	}
	return cut, nil
}
