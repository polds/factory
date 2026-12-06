package modelinfo

import "testing"

func TestDuplicateDeploymentUsesHigherRate(t *testing.T) {
	raw := []byte(`{
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]},
	    "model_info": {"input_cost_per_token": 0.000002, "output_cost_per_token": 0.000008, "cache_creation_input_token_cost": 0.000001}
	  }, {
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]},
	    "model_info": {"input_cost_per_token": 0.00003, "output_cost_per_token": 0.000004, "cache_creation_input_token_cost": 0.000004}
	  }, {
	    "model_name": "f",
	    "model_info": {"input_cost_per_token": 0.000001, "output_cost_per_token": 0.000004}
	  }]
	}`)
	price, ok := PriceFromModelInfo(raw, "m")
	if !ok || len(price.Models) != 2 {
		t.Fatalf("ok=%v models=%d", ok, len(price.Models))
	}
	primary := price.Models[0]
	if primary.InputCostPerToken != "0.00003" || primary.OutputCostPerToken != "0.000008" || primary.CacheCreationInputTokenCost != "0.000004" {
		t.Fatalf("primary %#v", primary)
	}
}

func TestUnpricedSiblingDeploymentFails(t *testing.T) {
	raw := []byte(`{
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]},
	    "model_info": {"input_cost_per_token": null, "output_cost_per_token": null}
	  }, {
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]},
	    "model_info": {"input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015}
	  }, {
	    "model_name": "f",
	    "model_info": {"input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015}
	  }]
	}`)
	if _, ok := PriceFromModelInfo(raw, "m"); ok {
		t.Fatal("null sibling was priced")
	}
	raw = []byte(`{
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]}
	  }, {
	    "model_name": "m",
	    "litellm_params": {"fallbacks": ["f"]},
	    "model_info": {"input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015}
	  }, {
	    "model_name": "f",
	    "model_info": {"input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015}
	  }]
	}`)
	if _, ok := PriceFromModelInfo(raw, "m"); ok {
		t.Fatal("deployment without model_info was priced")
	}
}

func TestExplicitEmptyFallbackListSkipsRouter(t *testing.T) {
	raw := []byte(`{
	  "router_settings": {"fallbacks": [{"m": ["f"]}]},
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": []},
	    "model_info": {"input_cost_per_token": 0.000001, "output_cost_per_token": 0.000004}
	  }, {
	    "model_name": "f",
	    "model_info": {"input_cost_per_token": 0.00003, "output_cost_per_token": 0.00015}
	  }]
	}`)
	price, ok := PriceFromModelInfo(raw, "m")
	if !ok || len(price.Models) != 1 || price.Models[0].Name != "m" {
		t.Fatalf("ok=%v models=%v", ok, price.Models)
	}
}

func TestAllZeroDeploymentRejected(t *testing.T) {
	t.Run("lone", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": 0, "output_cost_per_token": 0}
		  }]
		}`)
		if price, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatalf("all-zero deployment was priced: %#v", price.Models)
		}
	})
	t.Run("sibling max", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": 0, "output_cost_per_token": 0}
		  }, {
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015}
		  }]
		}`)
		if price, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatalf("zero sibling was priced from the other deployment: %#v", price.Models)
		}
	})
	t.Run("decimal zero", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": 0.0, "output_cost_per_token": 0}
		  }]
		}`)
		if price, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatalf("decimal zero deployment was priced: %#v", price.Models)
		}
	})
	t.Run("fallback", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": ["f"]},
		    "model_info": {"input_cost_per_token": 0.000001, "output_cost_per_token": 0.000004}
		  }, {
		    "model_name": "f",
		    "model_info": {"input_cost_per_token": 0, "output_cost_per_token": 0}
		  }]
		}`)
		if price, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatalf("all-zero fallback was priced: %#v", price.Models)
		}
	})
	t.Run("null still closed", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": null, "output_cost_per_token": null}
		  }]
		}`)
		if _, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatal("null rates were priced")
		}
	})
	t.Run("missing still closed", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []}
		  }]
		}`)
		if _, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatal("missing model_info was priced")
		}
	})
	t.Run("negative still closed", func(t *testing.T) {
		raw := []byte(`{
		  "data": [{
		    "model_name": "m",
		    "litellm_params": {"fallbacks": []},
		    "model_info": {"input_cost_per_token": -1, "output_cost_per_token": 0.000004}
		  }]
		}`)
		if _, ok := PriceFromModelInfo(raw, "m"); ok {
			t.Fatal("negative rate was priced")
		}
	})
}

func TestZeroOnOneSideStillPriced(t *testing.T) {
	raw := []byte(`{
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": []},
	    "model_info": {"input_cost_per_token": 0, "output_cost_per_token": 0.000004}
	  }]
	}`)
	price, ok := PriceFromModelInfo(raw, "m")
	if !ok || len(price.Models) != 1 || price.Models[0].InputCostPerToken != "0" || price.Models[0].OutputCostPerToken != "0.000004" {
		t.Fatalf("ok=%v models=%v", ok, price.Models)
	}
	raw = []byte(`{
	  "data": [{
	    "model_name": "m",
	    "litellm_params": {"fallbacks": []},
	    "model_info": {"input_cost_per_token": 0.000001, "output_cost_per_token": 0}
	  }]
	}`)
	price, ok = PriceFromModelInfo(raw, "m")
	if !ok || len(price.Models) != 1 || price.Models[0].InputCostPerToken != "0.000001" || price.Models[0].OutputCostPerToken != "0" {
		t.Fatalf("ok=%v models=%v", ok, price.Models)
	}
}
