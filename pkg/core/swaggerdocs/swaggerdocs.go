// Package swaggerdocs serves a service's Swagger UI and the flow diagrams its tags show.
package swaggerdocs

import (
	"io/fs"
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
)

// Swagger UI centers a tag's name against its description, which puts it halfway down a diagram.
const flowCSS = "\n.swagger-ui .opblock-tag{align-items:flex-start}.swagger-ui .opblock-tag small{min-width:0}.swagger-ui .opblock-tag img{max-width:100%;margin-top:8px}\n"

// Mount serves the swag instance name under /swagger/<name>/ and the SVG files in flows/ under /swagger/<name>/flows/.
func Mount(e *echo.Echo, name string, flows fs.FS) {
	base := "/swagger/" + name
	e.GET(base, func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, base+"/index.html")
	})
	e.GET(base+"/flows/*", echo.StaticDirectoryHandler(echo.MustSubFS(flows, "flows"), false))
	ui := echoSwagger.EchoWrapHandler(echoSwagger.InstanceName(name))
	e.GET(base+"/*", func(c echo.Context) error {
		if err := ui(c); err != nil || c.Param("*") != "swagger-ui.css" {
			return err
		}
		_, err := c.Response().Write([]byte(flowCSS))
		return err
	})
}
