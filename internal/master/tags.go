package master

import (
	"cmp"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type catalogTag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type tagBinding struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	TagIDs []string `json:"tagIds"`
}

func (s *Server) tagRoutes() {
	s.conditionalRoute("GET /api/tags", s.tagCatalog)
	s.route("POST /api/tags", true, s.saveTag)
	s.route("PUT /api/tags/{id}", true, s.saveTag)
	s.route("DELETE /api/tags/{id}", true, s.deleteTag)
	s.route("PUT /api/tags/assignments", true, s.saveTagBinding)
}

func (s *Server) tagCatalog(_ http.ResponseWriter, _ *http.Request) (any, error) {
	type assignments = map[string]map[string][]string
	out := struct {
		Tags        []catalogTag `json:"tags"`
		Assignments assignments  `json:"assignments"`
	}{Assignments: assignments{"site": {}, "upstream": {}}}
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		out.Tags, err = list[catalogTag](tx, "catalog-tag")
		if err != nil {
			return err
		}
		slices.SortFunc(out.Tags, func(a, b catalogTag) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
		bindings, err := list[tagBinding](tx, "tag-binding")
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			out.Assignments[binding.Kind][binding.ID] = binding.TagIDs
		}
		return nil
	})
	return out, err
}

func (s *Server) saveTag(_ http.ResponseWriter, r *http.Request) (any, error) {
	var tag catalogTag
	if err := read(r, &tag); err != nil {
		return nil, err
	}
	tag.Name = strings.Join(strings.Fields(tag.Name), " ")
	if tag.Name == "" || utf8.RuneCountInString(tag.Name) > 24 || strings.ContainsFunc(tag.Name, unicode.IsControl) {
		return nil, problem(400, "标签名称须为 1 到 24 个字符")
	}
	if !slices.Contains([]string{"teal", "blue", "purple", "amber", "rose", "slate"}, tag.Color) {
		return nil, problem(400, "请选择有效的标签颜色")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		tag.ID, err = objectID(tx, r, "catalog-tag")
		if err != nil {
			return err
		}
		tags, err := list[catalogTag](tx, "catalog-tag")
		if err != nil {
			return err
		}
		for _, other := range tags {
			if other.ID != tag.ID && strings.EqualFold(other.Name, tag.Name) {
				return problem(409, "已存在同名标签")
			}
		}
		return put(tx, "catalog-tag", tag.ID, tag)
	})
	return tag, err
}

func (s *Server) deleteTag(_ http.ResponseWriter, r *http.Request) (any, error) {
	tagID := r.PathValue("id")
	err := transaction(s.db, func(tx *sql.Tx) error {
		if _, err := load[catalogTag](tx, "catalog-tag", tagID); err != nil {
			return err
		}
		bindings, err := list[tagBinding](tx, "tag-binding")
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if !slices.Contains(binding.TagIDs, tagID) {
				continue
			}
			binding.TagIDs = slices.DeleteFunc(binding.TagIDs, func(id string) bool { return id == tagID })
			if err := storeTagBinding(tx, binding); err != nil {
				return err
			}
		}
		return remove(tx, "catalog-tag", tagID)
	})
	return ok(), err
}

func (s *Server) saveTagBinding(_ http.ResponseWriter, r *http.Request) (any, error) {
	var binding tagBinding
	if err := read(r, &binding); err != nil {
		return nil, err
	}
	if (binding.Kind != "site" && binding.Kind != "upstream") || binding.ID == "" {
		return nil, problem(400, "请选择有效的服务或上游")
	}
	slices.Sort(binding.TagIDs)
	binding.TagIDs = slices.Compact(binding.TagIDs)
	err := transaction(s.db, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM objects WHERE kind=? AND id=?", binding.Kind, binding.ID).Scan(&exists); err != nil {
			return err
		}
		for _, tagID := range binding.TagIDs {
			if _, err := load[catalogTag](tx, "catalog-tag", tagID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return problem(409, "所选标签已删除，请重新选择")
				}
				return err
			}
		}
		return storeTagBinding(tx, binding)
	})
	return binding, err
}

func storeTagBinding(db queryer, binding tagBinding) error {
	key := binding.Kind + ":" + binding.ID
	if len(binding.TagIDs) != 0 {
		return put(db, "tag-binding", key, binding)
	}
	// Saving an empty selection is also valid for an untagged resource.
	_, err := db.Exec("DELETE FROM objects WHERE kind=? AND id=?", "tag-binding", key)
	return err
}
