package examples

import "list"

#RoutesSchema:
	close({
		routes!: list.MinItems(1) & [...close({
			match!:    =~"^/"
			upstream!: =~"^https?://"
			timeout?:  =~"^([0-9]+(ms|s|m))+$"
		})]
	})
