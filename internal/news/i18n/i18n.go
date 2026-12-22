// Package i18n: ES/EN catalog of the API messages of the news module.
// Negotiation: users.language (if it is es|en) -> Accept-Language -> en.
//
// The catalog lives here because the keys are about feeds, folders and saved
// searches: nothing outside this module has a use for them. Resolving *which*
// language, on the other hand, is the same job in every module and moved to
// common/i18n with issue #138, when the reminder delivery engine needed it off
// -request. These are aliases and not a second type, so a Lang crossing the
// module boundary is the same value and not a conversion nobody remembers.
package i18n

import (
	common "github.com/gnacho/ocapps/internal/common/i18n"
)

// Lang is the language resolved for a request.
type Lang = common.Lang

const (
	ES = common.ES
	EN = common.EN
)

// Message catalog by stable key (the code of the error envelope).
var messages = map[string]map[Lang]string{
	"unauthorized": {
		ES: "no autorizado",
		EN: "unauthorized",
	},
	"admin_required": {
		ES: "requiere permisos de administrador",
		EN: "administrator role required",
	},
	"folder_not_found": {
		ES: "carpeta no encontrada",
		EN: "folder not found",
	},
	"feed_not_found": {
		ES: "feed no encontrado",
		EN: "feed not found",
	},
	"item_not_found": {
		ES: "elemento no encontrado",
		EN: "item not found",
	},
	"user_not_found": {
		ES: "usuario no encontrado",
		EN: "user not found",
	},
	"folder_exists": {
		ES: "ya existe una carpeta con ese nombre",
		EN: "a folder with this name already exists",
	},
	"feed_exists": {
		ES: "ya sigues este feed",
		EN: "you already follow this feed",
	},
	"invalid_folder_name": {
		ES: "nombre de carpeta no válido",
		EN: "invalid folder name",
	},
	"invalid_title": {
		ES: "título no válido",
		EN: "invalid title",
	},
	"invalid_url": {
		ES: "url no válida",
		EN: "invalid url",
	},
	"invalid_body": {
		ES: "cuerpo de la petición no válido",
		EN: "invalid request body",
	},
	"invalid_type": {
		ES: "tipo no válido",
		EN: "invalid type",
	},
	// #161: the three states of the read filter. Naming them in the message
	// saves the caller a trip to the docs for what is almost always a typo.
	"invalid_read_state": {
		ES: "estado de lectura no válido: usa unread, read o all",
		EN: "invalid read state: use unread, read or all",
	},
	"feed_unreadable": {
		ES: "no se ha podido leer el feed",
		EN: "could not read the feed",
	},
	// The four ways `feed_unreadable` used to swallow (#159). Each one says
	// what the user can do about it, because that is the difference between
	// them: check the address, wait, or look for the feed somewhere else.
	"feed_unreachable": {
		ES: "no se ha podido conectar con el sitio: comprueba la dirección o si está caído",
		EN: "could not reach the site: check the address, or whether it is down",
	},
	// NOT `feed_not_found`, which is taken and means "that subscription is not
	// in your account" - a local 404. This one is the origin answering 404 for
	// the URL being subscribed to, and giving them the same code would be the
	// very ambiguity this change is undoing.
	"feed_url_not_found": {
		ES: "esa dirección no existe en el sitio (404): comprueba la URL del feed",
		EN: "that address does not exist on the site (404): check the feed URL",
	},
	"feed_site_error": {
		ES: "el sitio ha respondido con un error: inténtalo más tarde",
		EN: "the site answered with an error: try again later",
	},
	"feed_not_a_feed": {
		ES: "la dirección responde, pero no es un feed RSS ni Atom",
		EN: "the address answers, but it is not an RSS or Atom feed",
	},
	"invalid_username": {
		ES: "nombre de usuario no válido",
		EN: "invalid username",
	},
	"invalid_password": {
		ES: "contraseña no válida (mínimo 8 caracteres)",
		EN: "invalid password (minimum 8 characters)",
	},
	"invalid_language": {
		ES: "idioma no válido",
		EN: "invalid language",
	},
	"invalid_role": {
		ES: "rol no válido",
		EN: "invalid role",
	},
	"user_exists": {
		ES: "ya existe una usuaria o usuario con ese nombre",
		EN: "a user with this name already exists",
	},
	"cannot_delete_self": {
		ES: "no puedes eliminar tu propia cuenta",
		EN: "you cannot delete your own account",
	},
	"cannot_delete_last_admin": {
		ES: "no se puede quitar el último administrador",
		EN: "cannot remove the last administrator",
	},
	"internal_error": {
		ES: "error interno",
		EN: "internal error",
	},
	"full_unavailable": {
		ES: "no se ha podido extraer el artículo completo",
		EN: "full article extraction unavailable",
	},
	"no_feeds_found": {
		ES: "no se han encontrado feeds en esa página",
		EN: "no feeds found on that page",
	},
	"invalid_query": {
		ES: "búsqueda no válida",
		EN: "invalid search query",
	},
	"invalid_theme": {
		ES: "tema no válido",
		EN: "invalid theme",
	},
	"invalid_reader_width": {
		ES: "ancho del lector no válido",
		EN: "invalid reader width",
	},
	"invalid_feed_interval": {
		ES: "intervalo de refresco no válido (5-1440 minutos)",
		EN: "invalid refresh interval (5-1440 minutes)",
	},
	"invalid_retention": {
		ES: "retención no válida (0-3650 días)",
		EN: "invalid retention (0-3650 days)",
	},
	"invalid_reader_font": {
		ES: "fuente del lector no válida",
		EN: "invalid reader font",
	},
	"invalid_reader_font_size": {
		ES: "tamaño de fuente no válido (13-20 px)",
		EN: "invalid font size (13-20 px)",
	},
	"feed_auth_required": {
		ES: "este feed requiere autenticación (usuario y contraseña)",
		EN: "this feed requires authentication (username and password)",
	},
	"invalid_credentials": {
		ES: "credenciales no válidas",
		EN: "invalid credentials",
	},
	"invalid_rule": {
		ES: "regla inválida (formato Campo=regex; campos: EntryTitle, EntryURL, EntryAuthor, EntryContent, EntryDate)",
		EN: "invalid rule (format Field=regex; fields: EntryTitle, EntryURL, EntryAuthor, EntryContent, EntryDate)",
	},
	"invalid_search": {
		ES: "nombre y consulta de búsqueda son obligatorios",
		EN: "search name and query are required",
	},
	"search_not_found": {
		ES: "búsqueda guardada no encontrada",
		EN: "saved search not found",
	},
	"rule_not_found": {
		ES: "regla no encontrada",
		EN: "rule not found",
	},
	"invalid_ntfy_topic": {
		ES: "topic ntfy inválido (letras, números, guiones y guion bajo, máx. 64)",
		EN: "invalid ntfy topic (letters, numbers, dashes and underscores, max 64)",
	},
	"invalid_link_hygiene": {
		ES: "higiene de enlaces inválida (off o clean)",
		EN: "invalid link hygiene (off or clean)",
	},
	"invalid_selector": {
		ES: "selector CSS no válido",
		EN: "invalid CSS selector",
	},
	// Push notifications (issue #138). These carry format verbs because the
	// caller fills in the count and the feed title; the two forms are separate
	// keys rather than one string with a plural rule, because Spanish and
	// English agree on where the plural falls here and a rule engine for two
	// languages that agree is machinery nobody has to maintain.
	"push_new_article": {
		ES: "%d artículo nuevo en %s",
		EN: "%d new article in %s",
	},
	"push_new_articles": {
		ES: "%d artículos nuevos en %s",
		EN: "%d new articles in %s",
	},
}

// T returns the translated message, unknown keys fall back to internal_error.
func T(lang Lang, key string) string {
	if m, ok := messages[key]; ok {
		if s, ok := m[lang]; ok && s != "" {
			return s
		}
		return m[EN]
	}
	return messages["internal_error"][lang]
}

// Negotiate resolves the language: explicit user preference and, if it is
// auto, the Accept-Language header, English by default. Kept as a thin wrapper
// so the call sites in this module read the same as before the move.
func Negotiate(userLang, acceptLanguage string) Lang {
	return common.Negotiate(userLang, acceptLanguage)
}
