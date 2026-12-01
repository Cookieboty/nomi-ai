package mainchat

func cloneRuntimeConfig(cfg RuntimeConfig) RuntimeConfig {
	if cfg.LongContext != nil {
		v := *cfg.LongContext
		cfg.LongContext = &v
	}
	if cfg.ContextLimit != nil {
		v := *cfg.ContextLimit
		cfg.ContextLimit = &v
	}
	return cfg
}
