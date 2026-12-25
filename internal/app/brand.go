// Package app contains the product modules.
package app

import "github.com/imranbru99/homey-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Switchplate", Tagline: "Flows you can try on yesterday",
	Description: "Switchplate is a self-hosted home hub built around flows: when something happens, and conditions hold, then do. Try each flow on a recorded day before it touches a lamp, and see for every change which flow, card or person was behind it.",
	Repo:        "https://github.com/imranbru99/homey-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "layers", Title: "Flows on a board", Text: "Cards for when, and, then and otherwise. Waits, repeats, variables and nested conditions. Next to the cards, the flow reads itself out in plain sentences."},
		{Icon: "play", Title: "A trial on a real day", Text: "Let a flow meet a day that your home has recorded. Minute by minute you see what it would have done, next to what really happened. Nothing moves."},
		{Icon: "help", Title: "Why did this happen?", Text: "Each change in the timeline can be followed back: the card, the flow and its version, what started it, and what caused that."},
		{Icon: "search", Title: "Conflicts before they happen", Text: "Finds flows that fight over a device, start each other in a circle, can never do anything, or refer to a device that is gone."},
		{Icon: "shield", Title: "Care with doors and heaters", Text: "Locks, alarms, garage doors and heaters need a permission from a manager for each flow. They never act on something old."},
		{Icon: "bolt", Title: "A safe start after a power cut", Text: "Each flow says whether it makes up for a missed start. Waits go on where they were. Commands expire and are not repeated late."},
		{Icon: "chart", Title: "Energy by the hour", Text: "Use and cost with your own tariff, cheap hours as a condition in flows, and this month next to the same days of the last one."},
		{Icon: "users", Title: "Presence by consent", Text: "Each person decides whether flows may know that they are home: not at all, only as somebody, or by name. Guests get a link with an end date."},
		{Icon: "plug", Title: "A bridge for real devices", Text: "A small program in your home speaks MQTT, with discovery messages in the Home Assistant style, and plain HTTP. It connects outwards only."},
	},
	FAQ: []platform.QA{
		{Q: "Which devices work with it?", A: "Devices that report over MQTT or answer plain HTTP requests, through the bridge program in this repository. It was tested against a small MQTT broker and HTTP devices written for the tests. No product of a named maker has been tested, and there are no ready connections to brands. Radio standards such as Zigbee or Z-Wave need a separate gateway that speaks MQTT."},
		{Q: "Can I look at it without any device?", A: "Yes. The simulated home adds 18 virtual devices with days behind them that its flows have really run through. You can switch things, press the button and pretend that a door is open."},
		{Q: "Do I need a language model?", A: "No. Everything works without one. With a model connected, you can write a sentence and get a draft of a flow. The draft passes the same checks as any other flow and stays off until a person confirms that they read it."},
		{Q: "What does a trial not know?", A: "It uses what the sensors recorded. If a flow would have switched a heater on, the recorded thermometer does not get warmer. Look at when it would have switched, not at how the room would have felt."},
		{Q: "What happens when the internet is down?", A: "The flows run on the server. If the server stands outside your home, the bridge cannot reach it then, and flows do not move real devices. Commands from that time expire. Run the server at home if you want to be independent of the connection."},
		{Q: "Is it a security system?", A: "No. Do not rely on it for smoke, water, burglary or medical alarms. Certified devices have to do that on their own."},
		{Q: "Is it connected to Homey?", A: "No. Switchplate is independent software. It is not made or endorsed by the makers of Homey, and it does not read their flows."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Flat", Blurb: "For a small home.", Limits: map[string]int64{"devices": 20, "flows": 12, "drafts": 20, "seats": 3, "days": 14}, Perks: []string{"20 devices", "12 flows", "14 days of history for trials", "3 people", "20 drafts by a model a month"}},
		{Key: "house", Name: "House", Blurb: "For a family home.", Price: 700, Limits: map[string]int64{"devices": 150, "flows": 120, "drafts": 300, "seats": 12, "days": 90}, Perks: []string{"150 devices", "120 flows", "90 days of history for trials", "12 people", "300 drafts by a model a month"}},
		{Key: "large", Name: "Large house", Blurb: "For big homes and shared houses.", Price: 2400, Limits: map[string]int64{"devices": -1, "flows": -1, "drafts": -1, "seats": -1, "days": 366}, Perks: []string{"Unlimited devices", "Unlimited flows", "A year of history for trials", "Unlimited people", "Unlimited drafts by a model"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/flows", Label: "Flows", Icon: "layers", Min: "viewer"}, {Href: "/app/clashes", Label: "Conflicts", Icon: "search", Min: "viewer"}, {Href: "/app/timeline", Label: "Timeline", Icon: "clock", Min: "viewer"}, {Href: "/app/devices", Label: "Devices", Icon: "plug", Min: "viewer"}, {Href: "/app/rooms", Label: "Rooms", Icon: "folder", Min: "viewer"}, {Href: "/app/energy", Label: "Energy", Icon: "bolt", Min: "viewer"}, {Href: "/app/rates", Label: "Tariff", Icon: "card", Min: "viewer"}, {Href: "/app/me", Label: "My presence", Icon: "check", Min: "viewer"}, {Href: "/app/guests", Label: "Guests", Icon: "share", Min: "manager"}, {Href: "/app/bridges", Label: "Bridges", Icon: "globe", Min: "manager"}, {Href: "/app/house", Label: "Home settings", Icon: "gear", Min: "manager"},
	},
	Metrics:   map[string]string{"drafts": "drafts by a model"},
	About:     []string{"A switchplate is the frame around a light switch. You touch it every day and never think about it. That is what a good home does with its automation.", "Most trouble with a clever home is one question: why did that light just go on? We built this around the answer. Every change knows its reason, and every flow can be tried on a day that has already happened."},
	DocsIntro: "Read devices, flows and energy, report values from your own scripts, and try flows on recorded days.",
}
