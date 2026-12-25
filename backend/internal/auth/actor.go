package auth

import "context"

const (
	ActorUser   = "user"
	ActorToken  = "token"
	ActorSystem = "system"
)

// Actor is who a request, or a job, is acting for. It is what the activity history shows.
type Actor struct {
	Name string
	Kind string
	IP   string
}

const actorContextKey contextKey = "actor"

func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorContextKey, a)
}

// ActorFrom returns who ctx is acting for; without anybody it is Refity itself.
func ActorFrom(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorContextKey).(Actor); ok {
		return a
	}
	return Actor{Name: "refity", Kind: ActorSystem}
}
