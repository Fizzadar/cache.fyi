package routes

import (
	"net/http"
)

func (rt *Routes) initStatsTemplates() error {
	var err error
	rt.getStatsTemplate, err = rt.parse("templates/stats.html")
	return err
}

func (rt *Routes) GetStats(w http.ResponseWriter, r *http.Request) {
	stats, err := rt.db.GetStats(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching database stats", err)
		return
	}

	templateResponse(w, http.StatusOK, rt.getStatsTemplate, struct {
		Section string
		Stats   interface{}
	}{"stats", stats})
}
