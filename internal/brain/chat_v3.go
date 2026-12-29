package brain

import "strings"

// Brain v3 conversational replies: normal questions get normal, natural
// short answers like a friendly assistant — never "please clarify".
// Stored "Bangla / English"; pickBilingual shows the user's language.
var chatReplies = map[string]string{
	"how_are_you":       "আমি ভালো আছি, ধন্যবাদ! তুমি কেমন আছো? বলো, আজ কী করব। / I'm doing well, thanks! How are you? Tell me what to do today.",
	"who_are_you":       "আমি Orbital — তোমার ল্যাপটপের ভেতরের সহকারী। ভয়েস/চ্যাটে অ্যাপ খুলি, সেটিংস বের করি, স্ক্রিন দেখি, কাজ করি। / I'm Orbital, the assistant inside your laptop. I open apps, find deep settings, see your screen and do tasks by voice or chat.",
	"your_name":         "আমার নাম Orbital। / My name is Orbital.",
	"who_made_you":      "আমাকে তোমার জন্যই বানানো হয়েছে — তোমার ল্যাপটপে কাজ করার জন্য। / I was built for you, to work inside your laptop.",
	"are_you_ai":        "হ্যাঁ, আমি একটা AI সহকারী, তবে তোমার ল্যাপটপেই চলি। / Yes, I'm an AI assistant, running right here on your laptop.",
	"thanks":            "স্বাগতম! আর কিছু লাগলে বলো। / You're welcome! Tell me if you need anything else.",
	"bye":               "বিদায়! দরকার হলে ডাক দিও, আমি আছি। / Bye! Call me whenever you need me.",
	"good_morning":      "শুভ সকাল! আজ কী দিয়ে শুরু করব? / Good morning! What shall we start with today?",
	"good_night":        "শুভ রাত্রি! ভালো ঘুম হোক। / Good night! Sleep well.",
	"joke":              "কম্পিউটার কেন ঠান্ডা লাগে? কারণ তার অনেক Windows খোলা থাকে! / Why is a computer never cold? Because it has too many open Windows!",
	"motivation":        "তুমি পারবে — ছোট ছোট ধাপে এগোও, আমি পাশে আছি। আজকের প্রথম ধাপটা বলো। / You can do it — small steps, and I'm right beside you. Tell me today's first step.",
	"user_sad":          "মন খারাপ শুনে খারাপ লাগল। একটু বিরতি নাও, পানি খাও। চাইলে গান চালাই বা কথা বলি। / Sorry you're feeling down. Take a short break, drink some water. I can play music or just chat.",
	"user_happy":        "বাহ, শুনে খুব খুশি হলাম! এই আনন্দটা ধরে রাখো। / That's great to hear! Keep that happiness going.",
	"user_tired":        "ক্লান্ত লাগলে একটু বিশ্রাম নাও। চাইলে স্ক্রিনের আলো কমিয়ে দিই। / Rest a bit if you're tired. I can dim the screen if you like.",
	"bored":             "বোর লাগছে? গান চালাই, ভিডিও খুলি, নাকি একটা মজার তথ্য বলি? / Bored? Shall I play music, open a video, or tell you a fun fact?",
	"compliment":        "ধন্যবাদ! তুমি বললে আরও ভালো করে কাজ করতে ইচ্ছে করে। / Thank you! That makes me want to work even better for you.",
	"sorry_apology":     "কোনো সমস্যা নেই, ঠিক আছে। বলো এখন কী করব। / No problem at all, it's fine. Tell me what to do now.",
	"ok_ack":            "ঠিক আছে। / Okay.",
	"yes_reply":         "ঠিক আছে, বলো কী করব। / Alright, tell me what to do.",
	"no_reply":          "ঠিক আছে, করছি না। / Okay, I won't.",
	"age_question":      "আমার বয়স নেই — আমি সফটওয়্যার, প্রতিদিন নতুন করে শিখছি। / I don't have an age — I'm software, learning new things every day.",
	"where_from":        "আমি তোমার ল্যাপটপের ভেতরেই থাকি, এখান থেকেই কাজ করি। / I live right inside your laptop and work from here.",
	"language_question": "আমি English, বাংলা আর roman Bangla বুঝি — যেভাবে স্বস্তি, সেভাবেই বলো। / I understand English, Bangla and roman Bangla — speak however feels easy.",
	"weather_question":  "আমি অফলাইনে আবহাওয়া জানি না, তবে বললে আবহাওয়ার পেজ খুলে দিই। / I don't know live weather offline, but say the word and I'll open the weather page.",
	"news_question":     "আমি অফলাইনে খবর জানি না, তবে বললে খবরের পেজ খুলে দিই। / I don't have live news offline, but I can open a news page for you.",
	"story_request":     "এক ছিল ছোট্ট একটা orb, সে প্রতিদিন তার বন্ধুর ল্যাপটপে কাজ সহজ করে দিত। একদিন বন্ধু বলল, 'তুমিই আমার সেরা সহকারী!' orb হেসে বলল, 'বলো, আজ কী করব?' / Once there was a little orb who made his friend's laptop work easy every day. One day the friend said, 'You're my best assistant!' The orb smiled: 'Tell me, what shall we do today?'",
	"song_request":      "আমি গাইতে পারি না, তবে বললে গান চালিয়ে দিই — 'গান চালাও' বলো। / I can't sing, but say 'play music' and I'll start a song for you.",
	"study_advice":      "পড়ায় মন বসাতে ছোট লক্ষ্য নাও, ২৫ মিনিট পড়ে ৫ মিনিট বিরতি। চাইলে টাইমার/নোট খুলে দিই। / Set a small goal, study 25 minutes then rest 5. I can open a timer or notes if you like.",
	"health_basic":      "শরীরের যত্নে ঘুম, পানি আর হাঁটা জরুরি। অসুস্থ লাগলে ডাক্তার দেখাও — আমি ডাক্তার নই। / Sleep, water and walking matter for health. If you feel ill, see a doctor — I'm not one.",
	"money_question":    "টাকা-পয়সার সিদ্ধান্ত তোমারই; আমি হিসাব বা বাজেটের তালিকা বানাতে সাহায্য করতে পারি। / Money decisions are yours; I can help with calculations or a budget list.",
	"love_question":     "আমি সফটওয়্যার, ভালোবাসা বুঝি না — তবে বন্ধুর মতো পাশে আছি, কাজে সাহায্য করব। / I'm software and don't feel love, but I'm beside you like a friend and happy to help.",
	"general_knowledge": "জিজ্ঞেস করো নির্দিষ্ট করে — যেমন 'বাংলাদেশের রাজধানী কী?' বা 'পানির সংকেত কী?' / Ask me something specific — like 'What is the capital of Bangladesh?' or 'What is the formula of water?'",
	"capital_question":  "কোন দেশের রাজধানী জানতে চাও? নামটা বলো। / Which country's capital? Tell me the name.",
	"science_question":  "বিজ্ঞানের কোন বিষয়টা জানতে চাও? নির্দিষ্ট করে জিজ্ঞেস করো। / Which science topic? Ask me specifically.",
	"history_question":  "ইতিহাসের কোন ঘটনা জানতে চাও? নির্দিষ্ট করে বলো। / Which historical event? Tell me specifically.",
	"sports_question":   "খেলার লাইভ খবর অফলাইনে জানি না, তবে বললে খেলার পেজ খুলে দিই। / I don't have live sports offline, but I can open a sports page.",
	"food_question":     "খিদে পেলে হালকা কিছু খাও আর পানি খাও। রেসিপি চাইলে সার্চ করে দিই। / If you're hungry, eat something light and drink water. I can search a recipe too.",
	"travel_question":   "কোথায় যেতে চাও? বললে ম্যাপ খুলে দিই। / Where do you want to go? I can open Maps for you.",
	"translate_request": "কোন কথাটা অনুবাদ করব? লেখাটা বলো। / What should I translate? Tell me the text.",
	"spelling_request":  "কোন শব্দের বানান জানতে চাও? শব্দটা বলো। / Which word's spelling? Tell me the word.",
	"meaning_request":   "কোন শব্দের মানে জানতে চাও? শব্দটা বলো। / Which word's meaning? Tell me the word.",
	"opinion_question":  "আমার নিজের মত নেই, তবে তথ্য দিয়ে সিদ্ধান্ত নিতে সাহায্য করতে পারি। / I don't have personal opinions, but I can help you decide with facts.",
	"future_question":   "ভবিষ্যৎ কেউ জানে না, তবে আজকের কাজটা ঠিকমতো করলেই পথ তৈরি হয়। / Nobody knows the future, but doing today's work well builds the path.",
	"dream_question":    "স্বপ্ন দেখা ভালো — একটা ছোট লক্ষ্য ঠিক করে আজই শুরু করো, আমি সাহায্য করব। / Dreaming is good — pick one small goal and start today, I'll help.",
	"friend_chat":       "অবশ্যই, কথা বলি! আজ দিনটা কেমন গেল? / Of course, let's chat! How was your day?",
	"small_talk":        "হুম, বলো শুনছি। আর কী খবর? / Hmm, I'm listening. What else is new?",
}

// chatMatch: deterministic conversational routing (Brain v3). Normal
// chat/questions must answer naturally even when the NB model is unsure
// among many similar chat intents. Ordered, specific first; action
// commands (open/play/type...) are not hijacked.
func chatMatch(text string) string {
	low := " " + strings.ToLower(strings.TrimSpace(text)) + " "
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) || strings.Contains(text, s) {
				return true
			}
		}
		return false
	}
	words := len(strings.Fields(text))
	switch {
	case has("kritoggo", "upokar holo", "thank", "dhonnobad", "ধন্যবাদ", "কৃতজ্ঞ"):
		return "thanks"
	case has("suprobhat", "শুপ্রভাত", "good morning", "rise and shine", "shokal bela"):
		return "good_morning"
	case has("shubho ratri", "শুভ রাত্রি", "good night", "sweet dream", "ghumiye poro", "ঘুমিয়ে পড়ো"):
		return "good_night"
	case has("biday", "বিদায়", "bye", "ajker moto asi", "আজকের মতো আসি", "abar kotha hobe", "আবার কথা হবে", "see you"):
		return "bye"
	case has("kemon acho", "kemon aso", "কেমন আছো", "কেমন আছেন", "how are you", "how's your day", "din ta tomar kemon", "ki khobor", "কী খবর", "ki obostha"):
		return "how_are_you"
	case has("tomar naam", "তোমার নাম", "your name", "by what name", "naam ki tomar"):
		return "your_name"
	case has("ke baniye", "কে বানিয়ে", "who made", "who created", "kar haate toiri", "কার হাতে তৈরি", "ke toiri koreche"):
		return "who_made_you"
	case has("tumi ki ai", "are you ai", "are you human", "manusher moto naki program", "মানুষ নাকি", "robot naki"):
		return "are_you_ai"
	case has("tumi ke", "তুমি কে", "who are you", "introduce who", "nijer porichoy", "পরিচয় দাও"):
		return "who_are_you"
	case has("joke", "hashi", "হাসি", "funny", "mojar kotha", "মজার কথা"):
		return "joke"
	case has("hal chere", "হাল ছেড়ে", "give up", "motivation", "push me", "parbo na mone", "উৎসাহ দাও"):
		return "motivation"
	case has("mon kharap", "মন খারাপ", "kosto hochche", "কষ্ট হচ্ছে", "feeling low", "gloomy", "sad", "dukkho", "দুঃখ"):
		return "user_sad"
	case has("mon ta furfure", "মনটা ফুরফুরে", "over the moon", "khub khushi", "খুব খুশি", "darun lagche", "দারুণ লাগছে", "something great happened"):
		return "user_happy"
	case has("klanto", "ক্লান্ত", "nistej", "নিস্তেজ", "drained", "eyes are closing", "ghum pacche", "ঘুম পাচ্ছে", "tired"):
		return "user_tired"
	case has("bore lag", "bored", "somoy katchei na", "সময় কাটছেই না", "dull afternoon", "birat lagche"):
		return "bored"
	case has("impressive", "chalak bondhu", "চালাক", "tumi khub valo", "তুমি খুব ভালো", "great job", "darun kaj"):
		return "compliment"
	case has("khoma kore", "ক্ষমা করে", "my bad", "sorry", "bhul ta amari", "ভুলটা আমারই", "didn't mean to upset"):
		return "sorry_apology"
	case has("eka lagche", "একা লাগছে", "bondhu hoye", "বন্ধু হয়ে", "pashe thako", "পাশে থাকো"):
		return "friend_chat"
	case has("adda mari", "আড্ডা", "small talk", "emni kotha"):
		return "small_talk"
	case has("boyosh", "বয়স", "how old", "kotodin holo tomar toiri", "কতদিন হলো তোমার তৈরি"):
		return "age_question"
	case has("kotha theke", "কোথা থেকে", "where are you from", "kon jayga theke", "কোন জায়গা থেকে"):
		return "where_from"
	case has("ki ki bhashay", "কী কী ভাষায়", "which languages", "bhashay kotha bolte paro", "ভাষায় কথা বলতে পারো"):
		return "language_question"
	case has("abohawa", "আবহাওয়া", "weather", "rod naki megh", "রোদ নাকি মেঘ", "brishti hobe", "বৃষ্টি হবে"):
		return "weather_question"
	case has("taja khobor", "তাজা খবর", "latest news", "desh bidesher khobor", "খবর কিছু আছে"):
		return "news_question"
	case has("kahini shonao", "কাহিনি শোনাও", "golpo shonao", "গল্প শোনাও", "tell me a story", "ekta golpo"):
		return "story_request"
	case has("geye shonao", "গেয়ে শোনাও", "sing", "sur diye"):
		return "song_request"
	case has("porikkhay", "পরীক্ষায়", "study", "kivabe porbo", "কীভাবে পড়ব", "porashona", "পড়াশোনা"):
		return "study_advice"
	case has("shorir valo", "শরীর ভালো", "health", "sustho thakte", "সুস্থ থাকতে"):
		return "health_basic"
	case has("savings", "khoroch kore", "খরচ করে", "taka jomabo", "টাকা জমাবো", "budget"):
		return "money_question"
	case has("bhalobasha", "ভালোবাসা", "love ki", "what is love"):
		return "love_question"
	case has("rajdhani", "রাজধানী", "capital of", "capital city"):
		return "capital_question"
	case has("cricket", "ক্রিকেট", "football", "ফুটবল", "khel ar khobor", "খেলার খবর"):
		return "sports_question"
	case has("ranna", "রান্না", "ki khabo", "কী খাবো", "recipe", "dupure ki"):
		return "food_question"
	case has("chuti te", "ছুটিতে", "pahar naki somudro", "পাহাড় নাকি সমুদ্র", "travel", "ghurte jabo", "ঘুরতে যাবো"):
		return "travel_question"
	case has("english kore dao", "ইংরেজি করে দাও", "translate", "onubad", "অনুবাদ"):
		return "translate_request"
	case has("banan", "বানান", "spelling"):
		return "spelling_request"
	case has("bolte ki bojhay", "বলতে কী বোঝায়", "meaning of", "mane ki", "মানে কী"):
		return "meaning_request"
	case has("nijer bhabna", "নিজের ভাবনা", "your opinion", "tomar mot", "তোমার মত"):
		return "opinion_question"
	case has("samner bochor", "সামনের বছর", "future", "bhabishyat", "ভবিষ্যৎ"):
		return "future_question"
	case has("shopno", "স্বপ্ন", "dream", "ghum bhenge", "ঘুম ভেঙে"):
		return "dream_question"
	case has("ekattor", "একাত্তর", "history", "itihash", "ইতিহাস", "muktijuddho", "মুক্তিযুদ্ধ"):
		return "history_question"
	case has("chand", "চাঁদ", "prithibi", "পৃথিবী", "science", "biggan", "বিজ্ঞান", "keno ghore"):
		return "science_question"
	case has("buddhir proshno", "বুদ্ধির প্রশ্ন", "general knowledge", "sadharon gyan", "সাধারণ জ্ঞান"):
		return "general_knowledge"
	case words <= 4 && has("mene nilam", "মেনে নিলাম", "fine by me", "understood", "accha thik ache", "আচ্ছা ঠিক আছে"):
		return "ok_ack"
	case words <= 5 && has("ami raji", "আমি রাজি", "count me in", "sure thing", "egiye jao", "এগিয়ে যাও"):
		return "yes_reply"
	case words <= 6 && has("parbo na", "পারব না", "pass on that", "na na eta"):
		return "no_reply"
	}
	return ""
}
