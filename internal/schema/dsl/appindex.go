package dsl

import "sync/atomic"

// appIndex 是 App 的按名索引（大应用，ADR-504）：按名查对象 / 角色、组成关系的上级、对象级 Action
// 原先每次线性扫描，校验大应用时随资源数平方增长。App 只在构建时追加资源，索引按各列表长度判断是否过期，
// 过期即重建；并发读时各自重建后原子替换，结果相同。
type appIndex struct {
	nObjects, nRoles, nActions int
	objects                    map[string]*Object
	roles                      map[string]*Role
	owners                     map[string]ownerRef
	actions                    map[string][]*Action
}

type ownerRef struct {
	obj *Object
	rel string
}

type appIndexCache struct{ p atomic.Pointer[appIndex] }

func (a *App) index() *appIndex {
	if a.base != nil {
		return a.base.index()
	}
	if ix := a.ix.p.Load(); ix != nil && ix.nObjects == len(a.Objects) && ix.nRoles == len(a.Roles) && ix.nActions == len(a.Actions) {
		return ix
	}
	ix := &appIndex{
		nObjects: len(a.Objects), nRoles: len(a.Roles), nActions: len(a.Actions),
		objects: make(map[string]*Object, len(a.Objects)), roles: make(map[string]*Role, len(a.Roles)),
		owners: map[string]ownerRef{}, actions: map[string][]*Action{},
	}
	for _, o := range a.Objects {
		if _, dup := ix.objects[o.Metadata.Name]; !dup { // 与线性扫描一致：同名取第一个
			ix.objects[o.Metadata.Name] = o
		}
		for _, rn := range sortedRelationNames(o) {
			if rel := o.Spec.Relations[rn]; rel.Composition {
				if _, dup := ix.owners[rel.Object]; !dup {
					ix.owners[rel.Object] = ownerRef{o, rn}
				}
			}
		}
	}
	for _, r := range a.Roles {
		if _, dup := ix.roles[r.Metadata.Name]; !dup {
			ix.roles[r.Metadata.Name] = r
		}
	}
	for _, ac := range a.Actions {
		ix.actions[ac.Spec.Object] = append(ix.actions[ac.Spec.Object], ac)
	}
	a.ix.p.Store(ix)
	return ix
}
