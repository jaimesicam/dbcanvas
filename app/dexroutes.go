package main

// dexRoutes is the Explorer's surface beyond the basic one in api_routes.go: each feature file
// lists its own endpoints, so a feature is read in one place.
func dexRoutes() []apiRoute {
	var out []apiRoute
	for _, f := range []func() []apiRoute{
		dexSessRoutes, dexWaitRoutes, dexActivityRoutes, dexMembersRoutes, dexSuggestRoutes,
		dexMeasureRoutes, dexCheckRoutes, dexNotesRoutes, dexAccessRoutes, dexNotebookRoutes,
		dexCompareRoutes, dexStageRoutes, dexMoreRoutes, dexSchemaRoutes, dexPlansRoutes, dexIndexKeepRoutes, dexOutRoutes, dexParamRoutes,
	} {
		out = append(out, f()...)
	}
	return out
}
